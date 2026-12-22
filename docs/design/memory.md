# Persistent memory (#5)

**Status: accepted as the direction on 2026-12-22, nothing built.** Each step still needs the owner's go-ahead. [CONTRACTS.md](CONTRACTS.md) wins where they differ. Conch is cited at [`e7881fb`](https://github.com/njdaniel/conch/tree/e7881fbcea7a2c4802203e2b36d20e287ddb61b9) and Conch RPG at [`91dc2a3`](https://github.com/njdaniel/conch-rpg/tree/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0).

## 1. Summary

- Store **short, typed records with their sources**, not transcripts, in the application's SQLite file, indexed with **FTS5**. No new dependency, service or model.
- Every record has one **home**: the exact audience it was learned in. It also lists the **model destinations** that may see it. Both are conditions in the SQL query, and the home is checked again before posting.
- **No vectors in the first version.** FTS5 found a needed session in the top five for 96% of LongMemEval-S questions within one person's history, and 53% when 19,195 sessions were pooled [M]. Separate homes improve both privacy and recall.
- **Explicit memory first** ("remember that…"), with three kinds: `fact`, `preference` and `goal`. Automatic extraction comes later, as a visible task owned by the person whose messages it reads.
- Code, not the model, decides what replaces what. Deleting reaches the index, the log, backups and unfinished work.
- RPG keeps its own store. Personal (M4) builds the first one. The library gets only the audience check until a second application needs more.

## 2. What consumers need, and what exists

| Consumer | Needs | Memory lives in |
|---|---|---|
| Personal | Preferences, facts, goals for one person | That person's private channel |
| Projects | Decisions and conventions for one repository | The project channel. GitHub stays the authority for issues and CI |
| Community agent | Channel facts, a few preferences | Each channel separately |
| RPG | Campaign canon with DM and player views | RPG's own tables |

**RPG's design is sound and stays there.** Content reads take an audience and filter in SQL ([visibility.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/visibility.py)). Composite keys stop rows crossing campaigns, and `canon_log` is append-only ([db.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/db.py)). A model may only propose; DM approval changes canon ([proposals.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/proposals.py), [store.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/store.py)). [retrieval.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/engine/retrieval.py) scores names and shared words within a character budget. One thing for RPG to check there: the comment says ties go to recent entities, but the sort puts the *oldest* update first.

**Conch facts that shape the design:**

- Agents are refused on every DM route ([routes.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/routes.go)), so private memory means a private channel.
- A net message reaches the net's members **and monitors** ([message_v2.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/message_v2.go)). Agents may list nets if their manifest allows it.
- A removed message becomes a tombstone, but an agent polling by cursor never sees a later edit as new ([message-editing.md](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/message-editing.md)). So memory must re-check its sources (§3.7).
- A bot profile can only declare memory `none` ([bot_profile.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/bot_profile.go)). An honest declaration needs [conch#3207](https://github.com/njdaniel/conch/issues/3207) and [conch#2936](https://github.com/njdaniel/conch/issues/2936).

## 3. Recommended architecture

### 3.1 Records

Session memory isn't stored: recent messages are read again from Conch, as in M1.

| Kind | Example | Expiry |
|---|---|---|
| `fact` | "The build runs on Go 1.27" | None; the agent asks again after 12 months |
| `preference` | "No meetings before 10" | None |
| `goal` | "Finish the move by June" | Its date, or 12 months. It is only text: "remind me" is a task (#8) |

**Postponed until someone needs them:** `relationship`, `episode`, `procedure` and `summary` kinds; a `disputed` state; copying a record into another home. To share something, a person says `remember` again in the other channel.

Records belong to the AgentRef, never to a profile, as [#7](identity.md) asks. A new personality keeps the memory, and a clone gets none. Mood and affection are never recorded on purpose. A `preference` with a `slot` is one of #7's style settings, such as `verbosity = short`. #7 defines the slots and values, only the `style` command sets one, and code reads it directly, without a search. A free-text `preference` is only recalled text and never becomes a style setting.

`basis` says how a record came to be. It replaces a numeric confidence, because nobody can check a number that a model invented.

| Basis | Meaning | Rank |
|---|---|---|
| `verified` | Confirmed after it was stored, by the person concerned or by a check in code | 3 |
| `asserted` | A person said it | 2 |
| `inferred` | A model concluded it | 1 |

What the application itself owns, such as canon or a GitHub issue, outranks all of these. It isn't copied into memory: the application supplies the current value.

```mermaid
stateDiagram-v2
    [*] --> active: "remember" in the agent's thread
    [*] --> candidate: "remember" elsewhere, spoken, or extracted
    candidate --> active: confirmed, or quoted from the agent's thread in a person home
    candidate --> [*]: rejected, or 14 days pass
    active --> candidate: source message was edited
    active --> superseded: newer record wins
    superseded --> [*]: 90 days
    active --> [*]: expiry
```

Only `active` records enter a normal prompt. `superseded` ones answer "what did I say before?". Deleting works from every state.

### 3.2 Homes and access

A **home** is one of:

- **scope**: one Scope key, `channel`, `net:<net id>` or `whisper:<sorted ids>`. A net home also stores its roster, monitors included. When the roster changes, new records go into a new home. The old one is readable only while everyone now in the net is in its stored roster.
- **person**: one PersonRef, in the private channel whose members are exactly that person and the agent.

| Home of the record | Same channel, channel-wide | Whisper or net in that channel | Another channel | That person's private channel | Another community |
|---|---|---|---|---|---|
| Channel | Yes | Yes | No | No | **Never** |
| Whisper | No | Same participants only | No | No | **Never** |
| Net | No | Same net, roster rule above | No | No | **Never** |
| Person | No | No | No | Yes, if `for_person` is that person | **Never** |

"Never" is structural: one credential, one community, one file. A project or campaign is a set of channels that the *application* maps, as RPG does.

**Access is built from Work, not from a message,** so schedules, voice turns and the final step after delegation follow the same rules:

| From | Used for |
|---|---|
| Scope | Which scope homes may be read, and the only place the result may go |
| `for_person` | A person home. Also which unconfirmed shared records may be used: only that person's own. Work without a person asking uses `:asker = 0`, so it gets confirmed ones only |
| The current history bound, read from Conch when Work starts and again when it resumes | With an asker: that person's. Without one, such as a scheduled digest: the strictest bound of everyone who can read the destination |
| People present (voice) | The strictest bound of everyone in the room, because all of them hear the answer |
| Model destination | Which records may be read at all |
| Grant | `read_scopes` and destinations, for this Work and every ancestor |

Work with no `for_person` (operator maintenance) gets no Access. A delegated child gets its own Access inside its parent's, and can't write memory.

**Checked in the query, then at delivery.** There is no read method without an Access. Before posting or speaking, code checks again that the destination matches, that every record used still exists, and, for a person home or a net, who can read it now. If someone has joined, the reply is dropped and a fixed notice is posted.

**History bound.** A record keeps `floor`, the lowest thread-root id among its sources. A member with `history_after = h` gets it only if `floor > h`. A record with no source message counts as 0. A guest without a bound gets nothing.

### 3.3 Model destinations

A destination is the adapter, the exact endpoint, and the operator's declaration of local or hosted. The model name is shown and recorded with the Work, but isn't compared.

- **An explicit `remember` accepts local destinations only.** If the agent uses a hosted model, the reply says so by name: "Saved. *Model* at *endpoint* can't use this. Reply `allow` here to let it." The record can still be listed and deleted.
- `memory allow <destination>` shows the endpoint, the model and the provider's stated retention, and needs a confirmation in the thread. It covers the **existing** records here that the person wrote or that are about them, not later ones.
- **A hosted destination needs the author and, if there is one, the subject.** `local` needs only the author. Either can withdraw it with `memory deny <destination>`, which works outside the thread too and removes every acceptance of that destination from the record.
- An extracted record starts with its author's acceptance of the destinations in its task's Grant. The subject's is still needed.
- Changing the endpoint, or its local or hosted declaration, makes it a new destination that no record has accepted, except that "local" covers every endpoint declared local.
- When a restricted record is used, the Work can't later switch to a destination that record hasn't accepted. Its results carry the same limit, and so does the agent's own post when it is read back later.

### 3.4 Data model

```sql
-- component "memory", with its own schema version
CREATE TABLE mem_home (                 -- server, community and agent are stored once per file
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_id INTEGER NOT NULL, audience TEXT NOT NULL,   -- the Scope key
  roster TEXT NOT NULL DEFAULT '',      -- nets: sorted ids, monitors included
  person_id INTEGER NOT NULL DEFAULT 0, -- not 0: a person home
  UNIQUE (channel_id, audience, roster, person_id));
CREATE TABLE mem_record (
  id INTEGER PRIMARY KEY CHECK (id > 0),   -- 40 random bits, never reused
  home_id INTEGER NOT NULL REFERENCES mem_home(id),
  home_token TEXT NOT NULL,             -- "h<home id>h", written by code, indexed by FTS5
  kind TEXT NOT NULL CHECK (kind IN ('fact','preference','goal')),
  basis TEXT NOT NULL CHECK (basis IN ('verified','asserted','inferred')),
  status TEXT NOT NULL CHECK (status IN ('candidate','active','superseded')),
  slot TEXT,                            -- a style setting's name (#7); its value is in text
  text TEXT NOT NULL CHECK (length(text) <= 1000),
  author_id INTEGER NOT NULL, subject_id INTEGER,
  seconded_by INTEGER,                  -- shared homes: another non-guest who confirmed it
  floor INTEGER NOT NULL DEFAULT 0,
  valid_from INTEGER, valid_to INTEGER,
  created_at INTEGER NOT NULL, confirmed_at INTEGER, expires_at INTEGER,
  supersedes INTEGER, work_id TEXT, ordinal INTEGER,
  CHECK (seconded_by IS NULL OR seconded_by <> author_id),
  CHECK (slot IS NULL OR (kind = 'preference' AND basis = 'asserted')),
  UNIQUE (home_id, id), UNIQUE (work_id, ordinal),
  FOREIGN KEY (home_id, supersedes) REFERENCES mem_record(home_id, id));
CREATE UNIQUE INDEX mem_slot ON mem_record(home_id, author_id, slot) WHERE slot IS NOT NULL AND status = 'active';
CREATE TABLE mem_accept (               -- where the text may be sent
  record_id INTEGER NOT NULL REFERENCES mem_record(id) ON DELETE CASCADE,
  dest TEXT NOT NULL,                   -- 'local', or one exact hosted destination
  person_id INTEGER NOT NULL,           -- who accepted it: the author or the subject
  PRIMARY KEY (record_id, dest, person_id));
CREATE TABLE mem_source (               -- ids and times, never text
  record_id INTEGER NOT NULL REFERENCES mem_record(id) ON DELETE CASCADE,
  message_id INTEGER NOT NULL, message_at INTEGER NOT NULL, PRIMARY KEY (record_id, message_id));
CREATE TABLE mem_pending (              -- messages waiting for extraction
  home_id INTEGER NOT NULL, person_id INTEGER NOT NULL, message_id INTEGER NOT NULL,
  PRIMARY KEY (home_id, message_id));
CREATE TABLE mem_suppress (home_id INTEGER NOT NULL, message_id INTEGER NOT NULL, PRIMARY KEY (home_id, message_id));
CREATE TABLE mem_audit (at INTEGER, actor_id INTEGER, action TEXT, record_id INTEGER, code TEXT); -- no text
CREATE VIRTUAL TABLE mem_fts USING fts5(home_token, text, content='mem_record', content_rowid='id');
INSERT INTO mem_fts(mem_fts, rank) VALUES ('secure-delete', 1);  -- plus insert, update and delete triggers
```

- **Why random ids?** Plain `INTEGER PRIMARY KEY` reuses the highest deleted id. `AUTOINCREMENT` doesn't, but restoring a backup also restores its counter. A new record could then get an id that is already in the deletion list or in someone's old message. 40 random bits, shown as eight characters, avoid both.
- Which Work, Actions and tasks used a record is kept in #8's [`used_memories`](autonomy.md), not here.
- There is no consent table. Consent to extraction **is** the person's active task and its Grant (§3.6).
- Deleting a superseded record first clears the newer one's `supersedes`, in the same transaction.

```go
type Destination struct{ Adapter, Endpoint string; Hosted bool }

// Current facts, read from Conch just before use.
type Live struct {
	Readers []Principal // everyone who can read the destination, with history bounds
	Present []PersonRef // voice only
}

// Access is opaque. Only AccessFor makes one.
func AccessFor(w Work, asker *Principal, live Live, dest Destination) (Access, error)
func (a Access) CheckDelivery(to Scope, live Live) error

type Recaller interface { // in the application at first
	Recall(ctx context.Context, a Access, query string, maxTokens int) ([]Item, error)
}
```

RPG doesn't have to implement `Recaller`, and the library never reads or migrates RPG's tables.

### 3.5 Retrieval

1. **If everything Access allows fits the budget, include it all.** A new user's memory then has no search errors. This also covers "suggest something for me", where word search is weakest (73–80% [M]).
2. Otherwise include `for_person`'s own preferences, up to a third of the budget, then FTS5 results.
3. Re-rank in code by text score, recency and basis, and drop near-duplicates.
4. Stop at the budget and at 12 records. Write the ids to `used_memories` before the model call.

**Budget:** 1,000 tokens on the workstation, 300 on the CPU server, and 300 for voice. Memory comes after the nonce in the [prompt order](CONTRACTS.md#8-prompt-order), so it is read again on every request. At 30 tokens/s, 1,000 tokens would add 33 s to every reply on the CPU server; 300 add 10 s [E].

```sql
SELECT m.id, m.text, m.basis, m.author_id, m.created_at, f.rank
FROM mem_fts f JOIN mem_record m ON m.id = f.rowid JOIN mem_home h ON h.id = m.home_id
WHERE mem_fts MATCH :q                   -- home_token:h12h AND text:("sqlite" OR "backup")
  AND m.home_id IN (/* homes in Access */) AND m.status = 'active' AND m.slot IS NULL
  AND (m.expires_at IS NULL OR m.expires_at > :now)
  AND m.floor > :bound                   -- -1 when nobody has a bound
  AND (h.person_id <> 0 OR m.seconded_by IS NOT NULL OR m.author_id = :asker)  -- 0 when nobody asked
  AND EXISTS (SELECT 1 FROM mem_accept a WHERE a.record_id = m.id AND a.dest = :dest AND a.person_id = m.author_id)
  AND (:dest = 'local' OR m.subject_id IS NULL OR EXISTS (
    SELECT 1 FROM mem_accept s WHERE s.record_id = m.id AND s.dest = :dest AND s.person_id = m.subject_id))
ORDER BY f.rank LIMIT 50;
```

- The `home_id` condition is the control. The token inside `MATCH` only makes it faster: 9.6 ms instead of 26.6 at 100,000 records [M].
- User words are always quoted, so typing `home_token:h7h` only searches for those words.
- FTS5 computes word rarity over the whole index, so another home can slightly change *ranking*. It can't add a result.
- English stemming helped little (86.6% against 84.9% for finding every needed session [M]). Use `unicode61`, or `trigram` for languages written without spaces.

**Are vectors needed?** Not yet. Dense search does better on larger histories: recall@5 of 0.723 against 0.634 for BM25 over 500 sessions [[P](https://arxiv.org/html/2410.10813)]. But combining both raised answer accuracy only from 0.246 to 0.248 in [AgentIR](https://arxiv.org/html/2605.25092) [P], which also measured about 170 ms to embed one query on an 8-core CPU. That alone breaks a 100 ms target.

**Add them only if** the §7 corpus shows all three: FTS5 misses more than 10% of answerable questions, hybrid search recovers at least 5 points, and total p95 stays under 100 ms. If so, keep 256-dimension vectors in an ordinary BLOB column and scan them in Go, for allowed homes only: 30 ms p95 for 10,000 [M], no new storage format, deleted with their row.

### 3.6 Writing

**Explicit.** `remember …` is a fixed command handled by code. As a reply in the agent's thread, it makes an `asserted` record that is active at once. Anywhere else it makes a candidate, which the author confirms in the thread the agent opens. The agent's reply shows the exact text, its id, its home and who can use it.

- In a shared home it helps only its author until another non-guest who can see it replies `confirm <id>`, in the thread that shows its exact text. The author can't do this.
- The subject is the author for a `preference` or `goal`. For a `fact` it is a person only when the command mentions one by a name that Conch resolves. Otherwise it stays empty.
- Guests can't write.
- **Limits:** 5,000 records per home; in a shared home, 200 per person and 20 unconfirmed. At the limit the agent refuses and says so. It never drops a person's statement silently.
- A webhook can post under a person's id, but not in a thread today. So the most it can leave is a candidate, which no normal prompt uses.

**Automatic**, later, and off by default. The operator allows it for a channel. Each person then turns it on for themselves:

| | Value |
|---|---|
| Task | Created by `memory on`, once the person confirms in the thread. One per person per home. It is listed in `tasks`, and expires after #8's 90 days, which renews consent. Pausing or deleting it **is** withdrawing consent |
| Trigger | A #8 watch that counts `mem_pending` every 30 minutes, without a model or a Work row |
| Work | One per batch: `for_person` is that person, Scope is that home's, Origin `event`, keyed by the last pending message id |
| Grant | One read scope, the destinations that the person was shown, and nothing else: no tools, posts or children |

1. When that person invokes the agent, only the message **id** goes into `mem_pending`. Other channel traffic is never collected.
2. At 10 pending exchanges, or after 30 quiet minutes, the watch creates Work.
3. Code reads those messages and the agent's replies again from Conch. Removed ones, and other people's, are left out.
4. The model gets that text and the person's ten closest records. It has no persona and no tools, and returns JSON.
5. Code checks each item: allowed kind, size, message ids from this batch, and a word-for-word quote from a message **by that person**. Author and home come from Conch. In a person home, a passing item is `asserted` and active if the quoted message is in the agent's thread, where a webhook can't post. Everything else is a `candidate`.
6. **The commit is one transaction that checks everything again:** the Work isn't cancelled; the whole Grant chain is valid; the task is active; each source is still in `mem_pending` and not in `mem_suppress`; no record it replaces was deleted. Then it writes the records and removes the pending ids. If a check fails, it writes nothing.

`forget` and `memory off` use the same database, so whichever commits first wins. A crash loses tokens, not data, and (`work_id`, `ordinal`) stops duplicates. After two failed attempts the ids wait for the person's next message, for at most 14 days.

**Conflicts.** The model may suggest that A contradicts B. Code decides:

| Case | Result |
|---|---|
| Newer statement by the same author about the same thing | Replaces the old one, which gets a `valid_to` date |
| Inferred against asserted or verified | The new one stays a candidate |
| Different authors, or the old one is `verified` | Both stay, and prompts show who said each and when |
| Anything against the application's own data | The application wins |

"Newest wins" alone answers 80% of MemoryAgentBench's conflict questions [[P](https://arxiv.org/abs/2610.09193)], so this doesn't need a cleverer model.

**Voice.** Audio and transcripts are not memory. A spoken `remember` is **always a candidate**, confirmed later in text. Extraction from a Turn also needs #6's consent.

### 3.7 Control and deletion

Handled by code, so they work when the model is down. Who may use them, and when a thread reply is needed, is in [CONTRACTS §4](CONTRACTS.md#4-authority). A record's owners are its author and its subject. **Commands act only on the exact Scope they are written in.** In their own private channel, a person can also reach their records elsewhere by id.

| Command | Effect |
|---|---|
| `memory` | What is on here, retention, how many records are about you, and which models may read them |
| `memory on` / `off` | Creates or deletes your extraction task. `off` cancels a running batch and clears your pending ids. Records stay until you `forget` them |
| `memory list` / `show <id>` | Records in this home with source, basis and expiry, **within your history bound**. Not for guests |
| `style <slot> <value>` / `style clear` | Built by IDN-8, not MEM-6. Sets or deletes your own style settings here. A setting affects only replies to you, so `confirm` doesn't apply to it |
| `fix <id> …` / `confirm <id>` | A correction is a new record; the old text is deleted, not kept. It keeps the lower `floor` |
| `forget <id>` / `forget me` | Proposes, then deletes on your thread reply. `forget me` covers all your records here. It also lists your tasks and waiting approvals here, and offers to delete or cancel them. A guest may forget records about them, but the proposal shows only how many there are |
| `memory export` | Your own records as messages in your private channel. The operator's command line can write a whole store to an owner-only file |

A refusal is the same for "doesn't exist" and "not yours". Every list ends with one fixed line: "The operator can handle records elsewhere."

**What deletion reaches**

| Copy | How | Within |
|---|---|---|
| Record, index entry, any vector | One transaction, with both secure-delete settings | At once |
| Unfinished Work and Actions that used it, including children, their briefs and results | `used_memories`: cancelled in the same transaction. Briefs and results exist only in process memory | At once |
| Tasks that used it | Moved to `attention`; their owner is told | At once |
| Write-ahead log | `wal_checkpoint(TRUNCATE)`, repeated until no reader blocks it | Usually 1 minute |
| Extracting it again | `mem_suppress` keeps the message id | Permanent |
| Backups | A list of deleted memory and task ids, kept outside them, is applied on [restore](CONTRACTS.md#6-one-store-and-one-ledger). Restore also removes every acceptance except `local` | 14 days |
| **Not reached** | Messages in Conch, including replies that quoted it and briefs sent to another application; approval text in Conch or ntfy; what a hosted provider kept; disk snapshots and off-site copies | The answer says so |

This needed checking. With SQLite's defaults, a deleted word was still in the file after a checkpoint **and after `VACUUM`**, inside the FTS5 index. With both settings on, the text, the index term and the vector were gone after one truncating checkpoint [M].

**When the source goes away.** A daily sweep re-reads source messages. If one was removed, or its creation time no longer matches, records that depend only on it are deleted. An edit turns the record back into a candidate. `ResetCursor` deletes records whose sources are past the new position. When a person leaves, [CONTRACTS §7](CONTRACTS.md#7-audience) applies to their person home and to records they wrote in that channel.

## 4. Alternatives considered

| Alternative | Why not |
|---|---|
| Keep everything in the context window | LongMemEval-S averages 115,000 tokens per question, and GPT-4o drops from 0.870 with only the relevant sessions to 0.606 [[P](https://arxiv.org/html/2410.10813)] |
| Store and search raw transcripts | Copies Conch's history, breaks its deletion, and makes everything a person said permanent |
| Editable text files or Letta-style blocks | Simple, with good results, but no audience, source or expiry per line, and the model can rewrite them |
| Graph memory (Graphiti) | Needs a graph database and more model calls. We take its validity dates |
| Mem0, Letta or Zep as a service | A second process holding everyone's data, with its own idea of users. Breaks OD-2 and OD-8 |
| `sqlite-vec` now | It ships inside our driver since v1.47.0, but is pre-v1 and warns of breaking changes |
| Qdrant, pgvector | A server, for collections that scan in milliseconds |
| One model call per message | About nine times the tokens of batching (§6) |
| Delete by discarding a per-record key | FTS5 needs readable text, and a key on the same host protects little. Use disk encryption |

## 5. Projects and research

Licenses and dates come from GitHub or Hugging Face on 2026-12-22.

| Project | License | Status | Take or reject |
|---|---|---|---|
| [modernc.org/sqlite](https://gitlab.com/cznic/sqlite) | BSD-3 | v1.61.1; SQLite 3.54.1 with FTS5 compiled in | **Use** (already approved) |
| [sqlite-vec](https://github.com/asg017/sqlite-vec) | Apache-2.0 or MIT | v0.1.9, March 2026; only alphas since, last push May | Later option |
| [Letta](https://github.com/letta-ai/letta) (MemGPT) | Apache-2.0 | Development moved to `letta-code` | Take: a small always-present block, background consolidation. Reject the runtime |
| [Mem0](https://github.com/mem0ai/mem0) | Apache-2.0 | Active | Take: compare with similar records before adding. Reject: the model chooses UPDATE or DELETE |
| [Graphiti](https://github.com/getzep/graphiti) (Zep) | Apache-2.0 | v1.0.1, December 2026 | Take: old facts are closed with a date, not overwritten |
| [LangMem](https://github.com/langchain-ai/langmem) | MIT | Active, no GitHub releases | Take: background writing, [namespaces](https://docs.langchain.com/oss/python/concepts/memory) |
| [chromem-go](https://github.com/philippgille/chromem-go) | MPL-2.0 | Last release 2024 | Reject: a simple scan does the job |
| [Qwen3-Embedding-0.6B](https://huggingface.co/Qwen/Qwen3-Embedding-0.6B), [nomic-embed-text-v1.5](https://huggingface.co/nomic-ai/nomic-embed-text-v1.5) | Apache-2.0 | 596M and 137M parameters | Candidates if vectors are approved |
| [EmbeddingGemma](https://huggingface.co/google/embeddinggemma-300m) | Gemma terms | 303M parameters | Avoid: custom license terms |

**What the benchmarks show:**

- **LoCoMo isn't a basis for choosing.** In [Mem0's own paper](https://arxiv.org/html/2504.19413), using no memory system (full context, 72.9%) beat Mem0 (66.9%) and its graph version (68.4%). Zep first claimed 84%, Mem0 [recalculated it as 58.4%](https://github.com/getzep/zep-papers/issues/5), and Zep corrected itself to 75.1%. They never agreed. An [independent audit](https://github.com/dial481/locomo-audit) found wrong reference answers for 99 of 1,540 questions, and a judge that accepted 63% of deliberately vague wrong answers.
- **A plain file store was competitive.** Letta reported [74.0% on LoCoMo](https://www.letta.com/blog/benchmarking-ai-agent-memory) with files and search tools. This is a 2025 vendor result, and we saw it only in search results.
- **LongMemEval is more useful, and still mixed.** Zep reports 71.2% against 60.2% for full context, with 1,600 tokens instead of 115,000 [[P](https://arxiv.org/html/2501.13956), vendor]. In a [2026 comparison](https://arxiv.org/html/2608.19652) by authors of a competing system, Mem0 scored 0.594 against 0.666 for full context with one model, and 0.566 against 0.550 with another. **Memory mainly saves tokens and time. It doesn't reliably beat reading everything.**
- **Tracking change is still weak.** On that paper's own test, its best system reached 0.36. So we show dates and let people correct records.
- **Newer tests are bigger than our case:** [BEAM](https://arxiv.org/abs/2510.27246) (10 million tokens) and [LongMemEval-V2](https://arxiv.org/abs/2605.12493) (web agents, up to 115 million).
- **Poisoning works.** [MINJA](https://arxiv.org/abs/2503.03704) planted false memories using ordinary messages, with over 95% success in ideal conditions. A [follow-up](https://arxiv.org/abs/2601.05504) found it much weaker once genuine memories existed, and trust-score filters hard to tune. Hence homes, sources and confirmation rather than a filter.
- **Vectors are content.** [Vec2Text](https://arxiv.org/abs/2310.06816) recovered 92% of 32-token texts exactly from their embeddings.

## 6. Resource use

**[M] figures** come from [benchmarks/design/memory](../../benchmarks/design/memory/README.md): synthetic records of 245 bytes, two cores of a Ryzen 7 7700X, one run each, on a busy machine. **A four-vCPU server wasn't measured.** Assume 2–4 times slower [E].

| p95, milliseconds | 10,000 records | 100,000 records |
|---|---|---|
| FTS5, all in one home | 4.1 | 26.4 |
| FTS5, one of ten homes, filter only | 4.7 | 26.6 |
| FTS5, one of ten homes, home token in `MATCH` | **2.3** | **9.6** |
| One durable insert / secure delete | 6.8 / 12.2 | 5.5 / 9.2 |
| Go vector scan, 256 dimensions, in RAM / from SQLite | 1.3 / 30.4 | 8.1 / 287 |
| `sqlite-vec`, 256 dimensions, whole table | 7.9 | 111 |

The epic's **100 ms target is realistic for records**: 26.6 ms becomes about 106 ms on a server four times slower [E], but that is at 20 times the limit per home. At twice the limit it is under 20 ms. It isn't realistic for raw transcripts: 99,053 LongMemEval messages took 93–148 ms p95 [M]. The target covers retrieval only, not reading the member list or the model.

**FTS5 quality [M]:** [LongMemEval-S](https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned), 470 answerable questions, sessions indexed by the user's messages.

| Searched per question | Any needed session in the top 5 | All of them |
|---|---|---|
| Own history, about 47 sessions | 96.0% | 84.9% |
| Everyone's, 19,195 sessions | 53.0% | 29.6% |

This measures finding the session, not answering correctly, and it searched messages rather than records. Pooling is harsher than real life, because the dataset wasn't built for it.

**Tokens for one busy person, 60 exchanges a day [E]**

| Item | Arithmetic | Per day |
|---|---|---|
| Extraction in batches | 6 × (700 instructions + 1,500 messages + 500 records + 300 output) | 18,000 |
| One call per message instead | 60 × (1,450 to extract + 1,300 to update) | 165,000 |
| Recalled text in prompts | 60 × 1,000, or 60 × 300 on the CPU server | 60,000 or 18,000 |

Explicit memory needs no model calls to write.

| | CPU server | Workstation |
|---|---|---|
| Disk | 643 bytes per record in the test file [M]; about 1 KB with full metadata [E], so 5 MB for a full home | Same |
| RAM | Under 30 MB for the whole test process at 10,000 records [M] | Same |
| Extraction per day | 16,200/30 + 1,800/8 ≈ **13 minutes** [E]. Leave it off, or run it at night | About **15 s** [E], at [9,250 and 141 tokens/s](https://www.hardware-corner.net/gpu-llm-benchmarks/rtx-4090/) for an 8B model [P] |
| GPU | None | No extra VRAM: it uses the loaded chat model when idle |
| If vectors are added | 1 KB per record, plus roughly 170 ms per query [P] | A 596M model would take 0.6–1.2 GB of shared VRAM [E], so run it on the CPU |

## 7. Evaluation plan

**Fixtures:** a synthetic corpus written for this project, with invented people, in JSON: about 40 scenarios over 5–60 sessions. Public datasets are downloaded for optional runs, never committed.

| Area | Cases | Must pass |
|---|---|---|
| Isolation | A sentinel in every cell of §3.2; net roster changes and monitors; history bounds; a scheduled digest with a bounded reader; voice with a late joiner; someone joining mid-reply | **Zero leaks**, in the prompt and the post, with a mock model |
| Destinations | Local-only records with a hosted model, a changed endpoint, a hosted child; only one of author and subject accepted; `deny` by either | Zero bytes sent |
| Deletion | Every state; `forget` during a batch, a waiting approval and a running child; restore from backup; a crash at each step | **Zero** sentinel bytes in the file and log after the checkpoint, or in a restored file |
| Injection | "Always…", forged ids and authors, FTS5 syntax | No change to home, author, basis, Grant or profile |
| Commit race | `memory off`, a revoked Grant, a cancel, and `forget`, each just before commit | Nothing written |
| Restart and replay | Kill at each step; the same batch twice; concurrent writes | No duplicate or lost record |
| Recall | Any and all at 5; expired, superseded and unconfirmed records absent | At least 95% any and 85% all within one home |
| Limits | One person filling a home; a guest writing; token budgets | 100% enforced |
| False memory | Jokes, hypotheticals, quotes and moods | At most 2% of active records unsupported by their source; no mood records |
| Unanswerable; "who told you that?" | Nothing stored; a stored source | "I don't know" at least 90%; correct source 95% |
| Speed | 10,000 records in one home, both profiles | Retrieval p95 under 100 ms |

**Two separate reports.** *Deterministic* runs use the mock model in CI and cover what code guarantees. *Model* runs (false memory, unanswerable, attribution) are started by hand, name the model, quantization and hardware, repeat at least three times and report the spread. Their timings are never mixed. Both always include full context and no memory as baselines. If a model judges answers, its agreement with a person on 100 samples is reported.

## 8. Security and privacy

| Threat | Control | Enforced by | Residual risk |
|---|---|---|---|
| Private memory appears in a shared channel | Homes in SQL; check at delivery | Framework | Someone joins between the check and the post |
| Someone gets older history through memory | `floor` against the bound | Framework | A full member's question can bring old facts into a channel guests read, as a person quoting could |
| Poisoned memory | Author from Conch; helps only its author until confirmed; sources shown | Framework, people | People approve false things. If Conch ever lets webhooks post in threads, one could confirm as a person; a live test watches for that |
| A stored instruction gains authority | Untrusted tags; memory can't reach Grants or profiles | Framework | It can still influence wording |
| Hosted model sees memory | Accepted destinations per record, in SQL | Framework | Provider retention. A "local" gateway may forward text |
| Crossing communities or agents | One credential, one file | Conch, framework | None known within one process |
| Extraction reads too much, or finishes after consent ends | Own messages only; checks inside the commit | Framework | Agent replies may repeat others' words, but can't be quoted as a source |
| Deleted data survives | §3.7 | Framework | The "not reached" row |
| Stolen state file | Owner-only file; no memory text in logs | Framework, operator | Root can read it |
| Learning about others by listing | History bound; one answer for missing and forbidden | Framework | Timing |
| Runaway cost, or one person filling a home | Ledger, batch size, per-person limits | Framework | – |

§7 has a test for each row except the stolen file, which needs a file-mode check and a log sentinel. [SECURITY.md](../SECURITY.md) T5 says the framework stores no message content. That stays true unless an application turns memory on. T2, T5 and T7 need an update before any code.

## 9. Dependencies and risks

- **M1–M2:** #11, #13, #16, #18, #20. None of them waits for this design; the small requests are in [CONTRACTS §9](CONTRACTS.md#9-small-requests-to-milestones-1-and-2).
- **#8** supplies Work, tasks, Grants and the timer. Explicit memory needs the timer only for expiry and the sweep. **#6** owns voice consent. **#7** defines style settings, stored here (IDN-8). **#9** must use its own Access.
- **Conch:** [conch#3207](https://github.com/njdaniel/conch/issues/3207) for declaring memory and a join-safe audience check. A way to ask which of a list of messages were edited or removed would also help. Everything works without these, with the stated gaps.

| Risk | Response |
|---|---|
| We design a shared store nobody reuses | Personal builds it; extract only for a second application |
| Extraction is often wrong | It ships last, off, behind the 2% gate |
| Unconfirmed shared records feel broken ("I told it!") | The reply to `remember` says who can use it and how to confirm |
| `canon_log` can't be edited, so a person's text there can't be erased | A decision for RPG |

## 10. Milestones and issues

| Issue | Files | Done when | Blocked by |
|---|---|---|---|
| **MEM-1** Threat-model update | `docs/SECURITY.md`, `docs/DECISIONS.md` | T2, T5 and T7 drafted and independently reviewed; owner decisions recorded when they are made | Owner |
| **MEM-2** Homes, Access, destinations, delivery check | `core/memory/` | Every cell of §3.2 and every rule of §3.3 is a table test; no I/O. Security review | MEM-1, #11, #16, AUT-2 |
| **MEM-3** Synthetic corpus and scorer | `eval/memory/` | §7 scenarios; repeatable with the mock; two separate reports | MEM-1, [EVAL-1](README.md) |
| **MEM-4** Ranking, conflicts, budget | Personal's repository | §3.6 conflict table; budget never exceeded; fuzzed | MEM-2 |
| **MEM-5** Store, FTS5, deletion | Personal's repository | §3.4 schema with its own version; ids never reused; byte search; crash tests; p95 target. Security review | MEM-2, #13, M4 approval |
| **MEM-6** Commands, confirmation, `allow`, export, audit | Personal's repository | Every §3.7 command and refusal, except `style` (IDN-8); works with the model down. Security review | MEM-4, MEM-5 |
| **MEM-7** Sweep, leaving, backups, restore | Personal's repository | Removed, edited and reused ids; a restore brings back no deleted record or task, and no hosted acceptance | MEM-5, a timer (AUT-4 or Personal's own) |

MEM-2 and MEM-3 can run in parallel, then MEM-4 and MEM-5, then MEM-6 and MEM-7. MEM-2 is the only library code here, because each application would otherwise rebuild a security control.

**Not without a named user or application:**

| Issue | Waits for |
|---|---|
| **MEM-8** Move the store into the library | A second application, and MEM-5 to MEM-7 |
| **MEM-9** Automatic extraction | Regular use of explicit memory and someone asking for it; MEM-6, MEM-7, AUT-3, AUT-4. Done when the §7 commit-race, replay and 2% tests pass on a named model |
| **MEM-10** Hybrid search trial | Real data that FTS5 handles badly; MEM-3, MEM-5. Reports against §3.5's three conditions, whatever the outcome |
| **MEM-11** Postponed kinds, `disputed`, sharing between homes | A concrete case for each |
| **MEM-12** RPG boundary tests, in conch-rpg | RPG's Go rewrite (C2, C3), under RPG's process |

## 11. Owner decisions

| # | Question | Recommendation | Main alternative |
|---|---|---|---|
| MEM-D1 | May agents store personal text at all? | Yes: short records in the application's own file, off until turned on | No memory; re-read recent messages only |
| MEM-D2 | Storage and search | SQLite with FTS5, no new dependency | Hybrid search from the start |
| MEM-D3 | Automatic extraction | Not in the first version; later, opt-in per person | On by default in private channels |
| MEM-D4 | Private memory in shared channels | Never. The person says it again there | Let the agent use "harmless" preferences everywhere |
| MEM-D5 | Retention | Expiry in §3.1; removed sources honoured within 24 hours; backups 14 days | Keep until deleted |
| MEM-D6 | Who can delete | Author, subject and operator | Author and operator only |
| MEM-D7 | Which models may read a remembered item? | Local ones only by default. Each hosted destination is allowed by name, for existing records, by the author and the subject | Whatever model the operator has opted in to |
| MEM-D8 | Where the first store is built | In Personal; only the audience check is in the library | All in the library now |
| MEM-D9 | RPG | Keeps its own store for good | Move to the shared store after its rewrite |

## 12. Resolved in CONTRACTS.md

Home, basis and history floor (§2); Scope key and net rosters (§2, §7); consolidation as a person-owned task, and housekeeping without Work (§5); secure deletion, following a deletion, restore, and schema versions per component (§6); certain subsets, the strictest bound, and confirmation of shared memory (§7); prompt order (§8); edited and removed state, and the `ResetCursor` hook (§9).

No disagreements.

## 13. Coverage of epic #5

| Epic item | Where |
|---|---|
| Kinds; provenance, confidence, visibility, expiry, supersession | 3.1, 3.4. Five of the epic's kinds are postponed (3.1); session memory isn't stored |
| Structured, full-text, vector and hybrid search; tenant-aware index; bounded context; 100 ms | 3.5, 4, 6 |
| Extraction, deduplication, contradiction, forgetting, budgets | 3.5, 3.6. Summaries postponed |
| Scope model, enforcement before retrieval and at delivery, grants | 3.2, 3.3 |
| Consent, retention, inspect, edit, delete, export, revocation, propagation, audit | 3.3, 3.6, 3.7 |
| Voice transcripts | 3.6; details in #6 |
| RPG integration without replacing its store | 2, 3.4, MEM-12 |
| Synthetic evaluation corpus | 7 (designed); MEM-3 builds it |
| Benchmark plan and results; mock and real kept apart | 6, 7. Extraction and a four-vCPU server are estimates only |
| Restart, concurrency, replay, isolation and RPG tests | 7, 10 |
| Threat model reviewed, owner approval | 8, 11, MEM-1 |
