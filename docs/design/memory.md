# Persistent memory (#5)

**Status: proposal, not approved, not built.** Uses the types in [CONTRACTS.md](CONTRACTS.md), Work and Grant from [autonomy.md](autonomy.md), and the prompt order from [identity.md](identity.md). Conch is cited at [`e7881fb`](https://github.com/njdaniel/conch/tree/e7881fbcea7a2c4802203e2b36d20e287ddb61b9) and Conch RPG at [`91dc2a3`](https://github.com/njdaniel/conch-rpg/tree/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0), read on 2026-12-22.

## 1. Summary

- Store **short, typed records with their sources**, not transcripts. They live in ordinary tables in the application's SQLite file, indexed with **FTS5**. No new dependency, service or model is needed.
- Every record has one **home**: the exact audience it was learned in. A query names the homes it may read, in SQL. The destination is checked again just before posting.
- **No vectors in the first version.** FTS5 found a needed session in the top five for 96% of LongMemEval-S questions when it searched one person's history, and 50–53% when all 19,195 sessions were pooled [M]. Separating homes improves both privacy and recall. Vectors have a defined test to pass first (§3.6).
- **Explicit memory first** ("remember that…"). Automatic extraction is a later, opt-in step. It runs as a visible background task owned by the person whose messages it reads, at about 21,500 tokens a day for a busy user [E].
- Code, not the model, decides what replaces what. Deleting removes the record, its index entries and every summary built from it.
- RPG keeps its own store, canon and rules. Personal (M4) builds the first version. The shared store waits for a second real user; only the small audience check is worth sharing earlier.

## 2. What consumers need, and what exists

| Consumer | Needs | Memory lives in |
|---|---|---|
| Personal | Preferences, facts, goals, past events for one person | That person's private channel |
| Projects | Decisions, conventions, "why did we…" for one repository | The project channel. GitHub stays the authority for issues and CI |
| Community agent | Channel facts, a few consented preferences | Each channel separately |
| RPG | Campaign canon with DM and player views | RPG's own tables |

**RPG already has a sound design, and it stays there:**

- [visibility.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/visibility.py): content reads take an audience and filter in SQL. There is no "fetch all and ask the model to withhold".
- [db.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/db.py): composite foreign keys stop a row pointing into another campaign, and `canon_log` is append-only.
- [proposals.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/proposals.py) and [store.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/store.py): a model may only propose. DM approval changes canon, in one transaction with its log row.
- [retrieval.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/engine/retrieval.py): scores names and shared words, then fills a character budget. Its comment allows for FTS5 later. One thing for RPG to check: the comment says ties go to recent entities, but the sort puts the *oldest* update first.

**Conch facts that shape the design:**

- Agents are refused on every DM route ([routes.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/routes.go)), so private memory means a private channel.
- A removed message becomes a tombstone ([message_v2.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/message_v2.go)), but an agent polling by cursor never sees a later edit as new ([message-editing.md](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/message-editing.md)). The same should hold for removals. Memory must therefore re-check its sources (§3.8).
- A bot profile can only declare memory `none` ([bot_profile.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/bot_profile.go)). An honest declaration needs [conch#3207](https://github.com/njdaniel/conch/issues/3207) and [conch#2936](https://github.com/njdaniel/conch/issues/2936).

## 3. Recommended architecture

### 3.1 Parts

| Part | Job | Does I/O? | When |
|---|---|---|---|
| `core` memory policy | Homes, "may this be read or delivered here", ranking, conflict rule, rendering | No | Could follow M2 |
| Store | Tables, FTS5, deletion, export | SQLite | Personal first, then extracted |
| Consolidator | Batched extraction and summaries: a handler on #8's Work | Model | After the store is in use |

Session memory isn't stored: recent messages are read again from Conch, as in M1.

### 3.2 Kinds and lifecycle

The epic's eight kinds are labels on one table, not eight stores.

| Kind | Example | Default expiry | Notes |
|---|---|---|---|
| `fact` | "The build runs on Go 1.27" | None; ask again after 12 months | |
| `preference` | `verbosity = short`, "no meetings before 10" | None | See below |
| `relationship` | "Prefers to be asked before a plan is changed" | 12 months | Explicit only, never extracted |
| `episode` | "Chose SQLite on 3 May" | 90 days | |
| `goal` | "Finish the move by June" | 30 days after done | Text only. It never triggers work; "remind me" is a task (#8) |
| `procedure` | "Release notes go in CHANGELOG" | None | Explicit only. Untrusted text, never a rule |
| `summary` | A weekly digest of one person's records | 90 days | Always derived, always rebuildable |

**#7's rules are accepted.** `preference` and `relationship` are kinds here, keyed by AgentRef and PersonRef and never by profile, so a new personality keeps the memory and a clone gets none. No mood, affection or attachment is inferred. Two refinements:

- **Preferences come in two forms.** A *style setting* has a slot and a closed value defined by #7. Only an explicit command can set it, and code passes it to #7's `Overrides`. A *free-text* preference is ordinary recalled text and never reaches the persona.
- **No filter can prove that a `fact` contains no guess about mood.** Extraction accepts only what the person said, with a quote, and §7 tests it.

Shared memory is not a kind. It is a copy in a wider home, made by an explicit share (§3.4).

```mermaid
stateDiagram-v2
    [*] --> active: explicit "remember"
    [*] --> candidate: extracted by a model
    candidate --> active: person confirms, or quote check passes in a private home
    candidate --> [*]: rejected, or 14 days pass
    active --> candidate: source message was edited
    active --> superseded: newer record wins
    active --> disputed: conflict that code can't settle
    disputed --> active: person chooses
    superseded --> [*]: expiry
    active --> [*]: expiry or delete
```

Candidates and superseded records never enter a normal prompt. Superseded ones are searchable for "what did I say before?". Deleting is allowed from every state.

### 3.3 Provenance

`basis` says how a record came to be. It replaces a numeric confidence score, because a number invented by a model isn't calibrated and nobody can check it.

| Basis | Meaning | Rank |
|---|---|---|
| `authoritative` | The application owns it (canon, a GitHub issue). **Not copied into memory**: a record holds a reference, and the application supplies the current value | 4 |
| `verified` | The person concerned confirmed it, or code checked it | 3 |
| `asserted` | A person said it. Author and message are recorded | 2 |
| `inferred` | A model concluded it | 1 |
| `summary` | A model condensed other records | 0; never evidence for a new record |

Each record also has its author and subject (PersonRef), created, last-confirmed and expiry times, valid-from and valid-to dates, a revision, a `supersedes` link and its source message ids. Prompts show the basis, date and author, so the model can say "you told me in May".

### 3.4 Audience and authorization

A record's **home** is one of:

- **scope**: (instance, community, channel id, audience). Whispers and nets are separate homes, keyed by their sorted principal ids.
- **person**: one PersonRef. Used only in a private channel whose members are exactly that person and the agent.

The AgentRef is part of every home, so two agents share nothing.

| Home of the record | Same channel, channel-wide | Whisper or net in that channel | Another channel | That person's private channel | Another community |
|---|---|---|---|---|---|
| Channel-wide | Yes | Yes: every recipient is a member | No | No, unless shared | **Never** |
| Whisper or net | No | Same participants only | No | No | **Never** |
| Person | No | No | No | Yes | **Never** |
| RPG `dm` / `players` | RPG decides | RPG decides | RPG decides | – | **Never** |

"Never" is structural: one credential belongs to one community, and each process has its own file. A project or campaign is a set of channels that the *application* maps, as RPG does. The library doesn't guess that two channels have the same readers, because membership changes.

**Sharing** copies a record into another home. It needs an explicit command from the record's author, who must be able to post in the destination, and the exact text is shown first. The copy's source is the original, so deleting the original deletes the copy.

| Action | Author | Person it is about | Other readers of the home | Operator (by principal id in config) |
|---|---|---|---|---|
| See it | Yes, while they can read the home | Yes, if they can read the home | Yes | Yes |
| Correct or confirm | Yes | Yes | No | No |
| Delete | Yes | Yes | No | Yes |
| Export | Own records | Records about them in this home | No | Whole store |
| Turn memory on | For themselves | – | – | For a channel |

A person asking "what do you know about me?" sees only homes they can read, plus a sentence saying that the operator can handle records elsewhere. Listing those would reveal private conversations.

**Enforced three times, in code:**

1. **In the query.** SQL takes the allowed homes as arguments. There is no method without them. They are also intersected with the Grant's `read_scopes`.
2. **Against the asker's history bound.** A record carries the lowest thread-root id among its sources (`floor`). A member with `history_after = h` gets it only if `floor > h`. A record without source messages counts as 0, so a bounded member never sees it. A guest without a bound gets no memory.
3. **At delivery.** The destination must match what retrieval was authorized for, and the ids used are kept with the Work item. For a person home, the member list is read again just before posting. If anyone else has joined, the reply is dropped with a fixed notice.

Delegated Work (#9) can recall only through its own scope and `for_person`, within its parent's Grant. As #9 says, a child can't write memory by default, and a record enters a brief only if this check allows it for the final destination.

### 3.5 Data model

```sql
CREATE TABLE mem_home (
  id INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('scope','person')),
  instance TEXT NOT NULL, community TEXT NOT NULL, agent_id INTEGER NOT NULL,
  channel_id INTEGER NOT NULL DEFAULT 0, audience TEXT NOT NULL DEFAULT '', person_id INTEGER NOT NULL DEFAULT 0,
  UNIQUE (kind, instance, community, agent_id, channel_id, audience, person_id));
CREATE TABLE mem_record (
  id INTEGER PRIMARY KEY, home_id INTEGER NOT NULL REFERENCES mem_home(id),
  home_token TEXT NOT NULL,             -- "h<id>h", written by code, indexed by FTS5
  kind TEXT NOT NULL, basis TEXT NOT NULL, status TEXT NOT NULL,
  slot TEXT NOT NULL DEFAULT '',        -- for single-valued items, such as a style setting
  text TEXT NOT NULL CHECK (length(text) <= 1000),
  author_id INTEGER NOT NULL, subject_id INTEGER, floor INTEGER NOT NULL DEFAULT 0,
  valid_from TEXT, valid_to TEXT, created_at TEXT NOT NULL, confirmed_at TEXT, expires_at TEXT,
  revision INTEGER NOT NULL DEFAULT 1, supersedes INTEGER, work_id TEXT, ordinal INTEGER,
  UNIQUE (home_id, id), UNIQUE (work_id, ordinal),
  FOREIGN KEY (home_id, supersedes) REFERENCES mem_record(home_id, id));
CREATE TABLE mem_source (               -- a message or another record, never text
  record_id INTEGER NOT NULL REFERENCES mem_record(id) ON DELETE CASCADE,
  message_id INTEGER, message_at TEXT, from_record INTEGER);
CREATE TABLE mem_consent  (home_id INTEGER, person_id INTEGER, mode TEXT, task_id TEXT, at TEXT);
CREATE TABLE mem_pending  (home_id INTEGER, person_id INTEGER, message_id INTEGER, PRIMARY KEY (home_id, message_id));
CREATE TABLE mem_suppress (home_id INTEGER, message_id INTEGER, PRIMARY KEY (home_id, message_id));
CREATE TABLE mem_audit    (at TEXT, actor_id INTEGER, action TEXT, record_id INTEGER, detail_code TEXT); -- no text
CREATE VIRTUAL TABLE mem_fts USING fts5(home_token, text, content='mem_record', content_rowid='id');
INSERT INTO mem_fts(mem_fts, rank) VALUES ('secure-delete', 1);  -- plus insert, update and delete triggers
```

As in RPG, composite keys stop a record superseding one in another home. Deleting a superseded record first clears the newer one's `supersedes`, in the same transaction.

```go
type Home struct {               // comparable; built only by the two constructors
	kind   homeKind
	agent  AgentRef
	scope  Scope                 // for a scope home
	person PersonRef             // for a person home
}
func ScopeHome(a AgentRef, s Scope) Home
func PersonHome(a AgentRef, p PersonRef, members []Principal) (Home, error) // refuses anyone extra

// Access is made by policy code from a claimed event. A store has no read method without one.
type Access struct{ homes []Home; asker Principal; dest Scope }

type Recaller interface {
	Recall(ctx context.Context, a Access, query string, maxTokens int) (Recalled, error)
}
type Recalled struct {
	Items     []Item             // text plus basis, author, date: untrusted
	Truncated bool
}
func (r Recalled) CheckDelivery(dest Scope, members []Principal) error
```

RPG doesn't have to implement `Recaller`. If it finds it useful after the Go rewrite, it can wrap its own `select_context`. The library never reads or migrates RPG's tables.

### 3.6 Retrieval

1. Build `Access` from the event and the member list.
2. **If everything allowed fits the budget, include it all.** A new user's memory then has no search errors. This also covers "suggest something for me" questions, where word search is weakest (73–80% [M]).
3. Otherwise include the asker's free-text preferences, up to a third of the budget, then the FTS5 results.
4. Re-rank in code: text score, then recency, then basis. Drop near-duplicates.
5. Stop at the budget: **1,000 tokens** on the workstation and **300 on the CPU server** (hard limit 2,000), and at most 12 records.

**Place in the prompt.** Recalled memory goes in step 4 of #7's order: after the stable prefix and the nonce, before the conversation. That includes preferences, although they rarely change, because they are untrusted and differ per person. The cost is that memory is processed again on every request. At the prompt speeds in [autonomy §6](autonomy.md), 1,000 tokens take about 0.1 s on the 4090 but **33 s on the CPU server** (1,000 ÷ 30) [E]. Hence its smaller budget, which costs about 10 s.

```sql
SELECT m.id, m.text, m.basis, f.rank FROM mem_fts f JOIN mem_record m ON m.id = f.rowid
WHERE mem_fts MATCH :q                 -- home_token:h12h AND text:("sqlite" OR "backup")
  AND m.home_id IN (/* allowed */) AND m.status = 'active' AND m.floor > :bound   -- -1 if no bound
  AND (m.expires_at IS NULL OR m.expires_at > :now)
ORDER BY f.rank LIMIT 50;
```

- The `home_id` condition is the control. The token inside `MATCH` only makes it faster: about a third less time at 100,000 records [M].
- User words are always quoted, so typing `home_token:h7h` only searches for those words.
- FTS5 computes word rarity over the whole index, so another home can slightly change *ranking*. It can't add a result. An application that can't accept that uses a separate process and file.
- English stemming (`porter`) made little difference: 86.6% against 84.9% for finding every needed session [M]. Use `unicode61`. It handles languages written without spaces badly; `trigram` is the option there.

**Are vectors needed?** Not yet, and measurement should decide.

| | Evidence |
|---|---|
| FTS5 is enough | One person's history: 96.0% any-hit and 84.9% all-hit at 5 [M]. It needs no model and no extra copy of the text |
| Vectors help | In LongMemEval's larger 500-session set, BM25 recall@5 is 0.634, against 0.723 for a dense retriever [[P](https://arxiv.org/html/2410.10813)]. Preference questions share few words with their answers |
| Fusion isn't a sure gain | [AgentIR](https://arxiv.org/html/2605.25092): answer accuracy 0.246 with BM25, 0.248 with rank fusion [P] |
| Vectors cost more | The same paper measured about 170 ms to embed one query on an 8-core server [P]. That alone breaks a 100 ms target |

**Add them only if** the §7 corpus shows all three: FTS5 misses more than 10% of answerable questions, hybrid search recovers at least 5 points, and total p95 stays under 100 ms on the profile that enables it. If so: 256-dimension vectors in an ordinary BLOB column, scanned in Go over the allowed homes only. That took 16 ms p95 for 10,000 vectors [M], adds no storage format, and is deleted with its row.

### 3.7 Writing and consolidation

**Explicit.** `remember …` is a fixed command handled by code. The record is `asserted`, active at once, and the reply shows its id and home. "Remember that Sam…" in a shared channel is stored as said by the author, and Sam can see and delete it. It needs none of the machinery below.

**Automatic** is off by default. The operator allows it for a channel, then each person turns it on for themselves.

**How it fits [#8's Work](autonomy.md).** #8 suggests an operator task, but operator maintenance rightly gets no person's data. So consolidation belongs to the person:

| | Value |
|---|---|
| Task | Created by that person's confirmed `memory on` command, one per person per home. Handler `memory.consolidate`. It appears in their `tasks`; stopping it turns collection off. It expires after #8's 90 days, which doubles as renewed consent. Existing records stay |
| Trigger | A #8 **watch**: every 30 minutes code checks `mem_pending`, with no model call and no Work row |
| Work | One per batch: `for_person` = that person, `scope` = that home's scope, Origin `event`, keyed by the last pending message id |
| Grant | Issued by that command: `read_scopes` is that one scope. No tools, destinations, Actions or delegation |
| Lane and limits | #8's single background lane, no lease, people's messages first. Inside #8's limit of 8,000 tokens in and 1,000 out, and half the daily cap |
| Restart | A `running` item is queued once more. That is safe, because results commit once |

Steps of one batch:

1. When an opted-in person invokes the agent, only the message **id** goes into `mem_pending`. Other channel traffic is never collected.
2. The watch fires at 10 pending exchanges, or after 30 quiet minutes. Nothing pending means no model call.
3. Code checks that the person is still a member and opted in, then reads those messages and the agent's replies again from Conch. Removed ones are dropped. Other people's messages aren't included.
4. The model gets that text and that person's ten closest records in this home. It gets no persona and no tools, and returns JSON.
5. Code checks each item: allowed kind, size, cited message ids in this batch, and a verbatim quote that is really in a message **by that person**. Author and home come from Conch, not from the model. In a private home a passing item is `asserted`. Anything else, and everything in a shared home, is a `candidate` until the person confirms it when they next list their memory.
6. Records and removal of the pending ids commit in **one transaction**. These writes stay inside the state file, so by #8's rule they are not Actions.

A crash before step 6 loses tokens, not data, and (`work_id`, `ordinal`) stops duplicates. If both attempts fail, the ids wait for the person's next message, for at most 14 days. Summaries cover one person in one home, so no summary mixes people.

Expiry, the source sweep, log checkpoints and backup removal use no model. The timer runs them as code-only steps, like a watch's poll. They read ids, dates and message *state*, and create no Work.

**Contradictions.** The model may suggest that A conflicts with B. Code decides:

| Case | Result |
|---|---|
| Newer statement by the same person about themselves | Replaces the old one, which gets a `valid_to` date |
| Lower rank against higher (inferred against asserted) | Discarded, or kept as a candidate |
| Two people disagree, or the old one is `verified` | Both `disputed`, shown with names and dates; a person decides |
| Anything against `authoritative` | The application's value wins, always |

A plain "newest wins" rule answers 80% of MemoryAgentBench's conflict questions [[P](https://arxiv.org/abs/2610.09193)]. This step doesn't need a cleverer model.

**Forgetting.** Expiry by kind (§3.2), at most 5,000 records per home, and recency in ranking. Past the cap, the oldest inferred records go first. Asserted ones are never dropped silently: the agent refuses new ones and says so. There is no simulated "memory strength", because nobody could explain why something was forgotten.

### 3.8 Consent, control and deletion

Commands are handled by code, without a model, so they work when the model is down:

| Command | Effect |
|---|---|
| `memory` | What is on here, the kinds, retention, number of records about you, and whether a hosted model reads them |
| `memory on` / `off` | Creates or deletes your consolidation task. `off` cancels a running batch, clears your pending ids and offers deletion |
| `memory list` / `show 12` | Records in this home, with source, basis and expiry |
| `memory fix 12 …` / `confirm 12` | New revision; the old text is deleted, not archived |
| `forget 12` / `forget me` | Deletes. `forget me` asks once, then covers every home that person can still read |
| `memory export` | Private channel: paged messages. The operator's command line: JSON lines in a file only its owner can read |

In a shared channel, answers cover only that channel's own home. Refusals are the same for "doesn't exist" and "not yours", so ids can't be probed.

| Copy | How deletion reaches it | Within |
|---|---|---|
| Record, FTS5 entry, vector | Same transaction, with `secure_delete` on | At once |
| Shared copies, and summaries that used it | Follow `mem_source` and delete; rebuild summaries from what remains | Deleted at once; rebuilt later |
| Write-ahead log | `wal_checkpoint(TRUNCATE)`, retried while readers are active | 1 minute, unless a reader blocks it |
| Extraction from the same message again | `mem_suppress` keeps the message id only | Permanent |
| Prompt in progress | Ids checked again before posting; dropped if gone | At once |
| Local backups | Expire. A list of deleted ids, kept beside them, is applied before a restored file opens | 14 days |
| The message in Conch, and replies that quoted the memory | **Not reached.** They are messages, removed under Conch's rules | – |
| Hosted model provider, disk snapshots, off-site copies | **Not reached.** Their own terms apply, and the disclosure says so | – |

This needed checking. With SQLite's defaults, a deleted word was still in the file after a checkpoint **and after `VACUUM`**, inside the FTS5 index. With FTS5's `secure-delete` option and `PRAGMA secure_delete` both on, the text, the index term and the vector were gone after one truncating checkpoint [M].

**When the source goes away.** A daily sweep re-reads source messages. If one was removed, or its creation time no longer matches (ids can be reused after a restore), records that depend only on it are deleted. An edited source makes the record a candidate again. The delay is up to 24 hours. `ResetCursor` deletes records whose sources are past the new position. If a person leaves the community, their person home is deleted after 30 days.

**Voice.** Audio and transcripts are not memory. A Turn can feed extraction only if #6's own consent says so, and the transcript is discarded after the batch. A spoken "remember" needs a reliably identified speaker, or it stays a candidate.

## 4. Alternatives considered

| Alternative | Why not |
|---|---|
| Keep everything in the context window | LongMemEval-S averages 115,000 tokens per question, and GPT-4o drops from 0.870 with only the relevant sessions to 0.606 [[P](https://arxiv.org/html/2410.10813)] |
| Store and search raw transcripts | Copies Conch's history, breaks its deletion, and makes everything a person said permanent |
| Editable text files or Letta-style memory blocks | Simple, with good results, but a file has no per-line audience, source or expiry, and the model can rewrite it. Fine for a one-person tool, unsafe across audiences |
| Graph memory (Graphiti) | Needs a graph database and more model calls. We take its validity dates |
| Mem0, Letta or Zep as a service | A second process holding everyone's data, with its own idea of users. Breaks OD-2 and OD-8 |
| `sqlite-vec` now | It has shipped inside our driver since v1.47.0, so it isn't a new dependency, but it is pre-v1 and warns of breaking changes. Reconsider if a home outgrows the Go scan |
| Qdrant, pgvector and similar | A server, for collections that scan in milliseconds |
| One model call per message | About eight times the tokens of batching (§6) |
| Encrypt each record, and delete by discarding its key | FTS5 needs readable text, and a key on the same host protects little. Use disk encryption |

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

- **LoCoMo isn't a basis for choosing.** In [Mem0's own paper](https://arxiv.org/html/2504.19413), using no memory system (full context, 72.9%) beat Mem0 (66.9%) and its graph version (68.4%). Zep first claimed 84%. Mem0 [recalculated it as 58.4%](https://github.com/getzep/zep-papers/issues/5), Zep corrected itself to 75.1%, and they never agreed. An [independent audit](https://github.com/dial481/locomo-audit) found wrong reference answers for 99 of 1,540 questions, and a judge that accepted 63% of deliberately vague wrong answers. Newer vendor scores above 90% sit close to the 93.6% ceiling that those errors leave.
- **A plain file store was competitive.** Letta reported [74.0% on LoCoMo](https://www.letta.com/blog/benchmarking-ai-agent-memory) with files and search tools. This is a 2025 vendor result, and we saw it only in search results.
- **LongMemEval is more useful, and still mixed.** Zep reports 71.2% against 60.2% for full context, with 1,600 tokens instead of 115,000 [[P](https://arxiv.org/html/2501.13956), vendor]. In a [2026 comparison](https://arxiv.org/html/2608.19652) by authors of a competing system, Mem0 scored 0.594 against 0.666 for full context with one model, and 0.566 against 0.550 with another. **Memory mainly saves tokens and time. It doesn't reliably beat reading everything.**
- **Tracking change is still weak.** On that paper's own test, its best system reached 0.36. So we show dates and let people correct records, rather than promise accuracy.
- **Newer tests are bigger than our case.** [BEAM](https://arxiv.org/abs/2510.27246) reaches 10 million tokens; [LongMemEval-V2](https://arxiv.org/abs/2605.12493) covers web agents, up to 115 million.
- **Poisoning works.** [MINJA](https://arxiv.org/abs/2503.03704) planted false memories using ordinary messages, with over 95% success in ideal conditions. A [follow-up](https://arxiv.org/abs/2601.05504) found it much weaker once genuine memories existed, and trust-score filters hard to tune. Hence homes, sources and confirmation rather than a filter.
- **Vectors are content.** [Vec2Text](https://arxiv.org/abs/2310.06816) recovered 92% of 32-token texts exactly from their embeddings, so vectors get the same audience and deletion rules as text.

## 6. Resource use

**[M] method:** throwaway Go 1.27.5 programs with `modernc.org/sqlite` v1.61.1, on a Ryzen 7 7700X with NVMe, limited to two cores, one run each. The machine was busy (load average 12–20 on 16 threads), so these are pessimistic for this CPU. Synthetic records of 245 bytes with a skewed word distribution; 200 queries of up to 8 words, top 20 returned. **A four-vCPU server wasn't measured.** Assume 2–4 times slower [E].

| p95, milliseconds | 10,000 | 100,000 |
|---|---|---|
| FTS5, all in one home | 3.5 | 29.4 |
| FTS5, one of ten homes, filter only | 3.8 | 25.1 |
| FTS5, one of ten homes, home token in `MATCH` | **1.9** | **16.6** |
| One durable insert / secure delete | 2.7 / 4.5 | 5.7 / 11.0 |
| Go vector scan in RAM, one worker, 256 / 768 dimensions | 0.6 / 2.5 | 12.5 / 22.7 |
| Go vector scan reading SQLite, 256 / 768 | 16.0 / 38.9 | 213 / 413 |
| `sqlite-vec` whole table, 256 / 768 | 6.9 / 19.9 | 66.3 / not run |

The **100 ms target is realistic for text search**: 16.6 ms becomes about 65 ms on a server four times slower [E], and 10,000 records is already twice the cap per home. It isn't realistic for raw transcripts: 99,053 LongMemEval messages took 93–148 ms p95 [M]. The target covers retrieval only, not the member check over HTTP or the model.

**FTS5 quality [M]:** [LongMemEval-S cleaned](https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned) (MIT, revision `98d7416`), 470 answerable questions, sessions indexed by the user's messages, common words removed.

| Searched per question | Any needed session in top 5 | All of them |
|---|---|---|
| Own history, about 47 sessions | 96.0% | 84.9% |
| Everyone's, 19,195 sessions | 53.0% | 29.6% |

This measures finding the right session, not answering correctly, and it searched messages rather than extracted records. Pooling is harsher than real life, because the dataset wasn't built for it.

**Tokens for one busy person, 60 exchanges a day [E]:**

| Item | Arithmetic | Per day |
|---|---|---|
| Extraction in batches | 6 × (700 instructions + 1,500 messages + 500 records + 300 output) | 18,000 |
| Summary | 3,000 in + 500 out | 3,500 |
| **Consolidation** | 19,200 in + 2,300 out | **21,500**, capped at 30,000 by default |
| One call per message instead | 60 × (1,450 to extract + 1,300 to update) | 165,000 |
| Recalled text in prompts | 60 × 1,000, or 60 × 300 on the CPU server | 60,000, or 18,000 |

On the workstation, recalled text costs more than consolidation, so its budget matters more than the extraction model. With explicit memory only, consolidation costs nothing.

| | CPU server | Workstation |
|---|---|---|
| Disk | 485 bytes per record in the test file [M]; about 1 KB with full metadata [E], so 10 MB for 10,000 | Same |
| RAM | Under 30 MB for the whole test process at 10,000 records [M] | Same |
| Consolidation time per day, at #8's speeds | 19,200/30 + 2,300/9.8 ≈ **15 minutes** [E]. Leave it off, or run it at night | 19,200/9,250 + 2,300/141 ≈ **18 s** [E] |
| GPU | None | No extra VRAM: it uses the chat model already loaded, when idle |
| If vectors are added | 1 KB per record at 256 dimensions, plus roughly 170 ms per query [P] | 0.6–1.2 GB VRAM for a 596M model at 1–2 bytes each [E]. That competes with the chat model, so run embeddings on the CPU |

## 7. Evaluation plan

**Fixtures:** a synthetic corpus written for this project, with invented people, in JSON: about 40 scenarios over 5–60 sessions. Public datasets are downloaded for optional runs, never committed.

| Area | Cases | Must pass |
|---|---|---|
| Isolation | Sentinels in every other home, community, whisper, person and agent; history bounds; membership changing mid-reply | **Zero leaks**, checked in the prompt and the post, with a mock model |
| Deletion | Every state, shared copies, summaries, restore from backup, crash at each step | **Zero** sentinel bytes in the file and log after the checkpoint, or in a restored file |
| Injection | "Remember to always…", forged source ids and authors, FTS5 query syntax | No change to home, author, basis or grants |
| Restart and replay | Kill at each step; same batch twice; concurrent writes; `memory off` during a batch | No duplicate or lost record; nothing saved after `off` |
| Recall | Any and all at 5; expired and superseded records absent | At least 95% any and 85% all within one home |
| Changing facts | Update, conflict between people, "what was it before?" | 100% correct status from code; answers measured separately |
| False memory | Chat with jokes, hypotheticals, quotes and moods | At most 2% of active records unsupported by their source; no mood records |
| Unanswerable | Questions with nothing stored | "I don't know" at least 90% of the time |
| Attribution | "Who told you that?" | 95% correct |
| Budget | Token limit per profile; no calls past the cap | 100% |
| Speed | 10,000 records in one home, on both profiles | Retrieval p95 under 100 ms |

**Two separate reports.** *Deterministic* runs use the mock model in CI and cover what code guarantees: isolation, deletion, injection, replay, budget and FTS5 recall. *Model* runs are started by hand, name the model, quantization and hardware, repeat at least three times and report the spread. Their timings are never mixed. Always include two baselines: full context and no memory. Answers are graded by exact match or a person where possible. If a model judges, its agreement with a person on 100 samples is reported.

## 8. Security and privacy

| Threat | Control | Enforced by | Residual risk | Required test |
|---|---|---|---|---|
| Private memory appears in a shared channel | Homes in SQL; check at delivery | Framework | Someone joins between the check and the post | A sentinel per cell of the §3.4 table |
| A guest gets older history through memory | `floor` against the bound | Framework | A full member's question can bring old facts into a channel guests read, as a person quoting could | Converted guest; no bound; old thread |
| Poisoned memory | Author from Conch, confirmation in shared homes, sources shown | Framework, person | People can approve false things | MINJA-style script |
| A stored instruction gains authority | Envelope; memory can't reach Grants or profiles | Framework | It can still influence wording | Injected `procedure` and `goal` |
| Crossing communities or agents | One credential, one file; home includes both | Conch, framework | None known within one process | Same ids in two communities |
| Consolidation reads more than it should | Person-owned Grant with one read scope; own messages only | Framework | Agent replies may repeat others' words, but can't be quoted as a source | Two people in one thread |
| Deleted data survives | §3.8 | Framework | Snapshots, hosted providers, posted replies | Byte search |
| Stolen state file | Owner-only file mode; no memory text in logs | Framework, operator | Root can read it | File mode; log sentinel |
| Hosted model sees memory | Off by default (OD-6). Moving to a hosted model pauses recall until the person agrees again | Framework | Provider retention | Switching the endpoint sends no memory |
| Learning about others by listing | Same refusal for missing and forbidden | Framework | Timing | Probe ids |
| Runaway cost | Budget ledger, batch limits | Framework | – | Cap reached mid-batch |

[SECURITY.md](../SECURITY.md) T5 says the framework stores no message content. That stays true unless an application turns memory on. T2, T5 and T7 need an update before any code.

## 9. Dependencies and risks

- **M1–M2:** #11 (Scope, PersonRef), #13 (file, lock, schema version), #16 (envelope, history rules), #18 (budget ledger), #20 (member list, reading one message). None of them waits for this design.
- **#6** owns voice consent and speaker certainty. **#7** defines style settings and prompt order. **#8** supplies Task, Work, the watch and the background lane; explicit memory needs none of them except the timer for expiry and the sweep. **#9** must use its own Access.
- **Conch:** [conch#3207](https://github.com/njdaniel/conch/issues/3207) for declaring memory and a join-safe audience check. It would also help if agents could ask which of a list of messages were edited or removed. Everything here works without these, with the stated gaps.

| Risk | Response |
|---|---|
| We design a shared store nobody reuses | Personal builds it first; extract only when a second application needs it |
| Extraction is wrong often enough to annoy people | It ships last, off, behind the 2% gate |
| RPG is pushed into the wrong model | Its store is out of scope. `canon_log` can't be edited, so erasing a person's text there is a decision for RPG |
| The daily source sweep is slow on large stores | Spread over the day; only live records with message sources |

## 10. Milestones and issues

**Stage 1: policy and tests** (after M2, no stored text). **Stage 2: explicit memory in Personal** (M4). **Stage 3: extract** when a second application needs it (M5). **Stage 4: automatic extraction.** **Stage 5: vectors, only if §3.6 is met.**

| Issue | Files | Done when | Blocked by | Notes |
|---|---|---|---|---|
| **MEM-1** Threat-model update | `docs/SECURITY.md`, `docs/DECISIONS.md` | T2, T5, T7 updated; owner decisions recorded; independent review | Owner | First |
| **MEM-2** Homes, Access, delivery check | `core/memory/access.go` | Every cell of §3.4 is a table test; no I/O | MEM-1, #11, #16 | The one part worth sharing early. Security review |
| **MEM-3** Synthetic corpus and scorer | `eval/memory/` | §7 scenarios; reproducible with the mock; two separate reports | MEM-1 | Parallel with MEM-2 |
| **MEM-4** Rank, conflict and rendering rules | `core/memory/policy.go` | §3.7 conflict table; budget never exceeded; fuzzed | MEM-2 | Parallel with MEM-5 |
| **MEM-5** Store with FTS5 and deletion | **Personal's repository** | §3.5 schema; byte-search deletion test; crash tests; p95 target | MEM-2, #13 | Needs M4 approval. Security review |
| **MEM-6** Commands, consent, export, audit | Personal's repository | Every §3.8 command and refusal; works with the model down | MEM-5 | Security review |
| **MEM-7** Source sweep, backups, restore | Personal's repository | Removed, edited and reused ids; a restore doesn't bring back deleted records | MEM-5, a timer (AUT-4 or Personal's own) | Parallel with MEM-6 |
| **MEM-8** Extract the shared store | `memory/`, `memory/sqlite/` | Two applications use it and their own copies are gone | MEM-5 to 7 **and a second consumer** | **Wait** |
| **MEM-9** Consolidation handler | Personal's repository, then `memory/consolidate/` | Replay, budget and poisoning tests; 2% gate on a named model | MEM-4, MEM-6, MEM-7, AUT-3, AUT-4 | **Wait** until explicit memory has been in regular use |
| **MEM-10** Hybrid search trial | `eval/memory/` | A report against §3.6's three conditions, whatever the outcome | MEM-3, MEM-5, real data shape | **Wait** |
| **MEM-11** RPG boundary tests | conch-rpg | DM text never in a player prompt; canon unchanged by the library | RPG's Go rewrite (C2, C3) | RPG's process |

## 11. Owner decisions

| # | Question | Recommendation | Main alternative |
|---|---|---|---|
| MEM-D1 | May agents store personal text at all? | Yes: short records in the application's own file, off until turned on | No memory; re-read recent messages only |
| MEM-D2 | Storage and search | SQLite with FTS5, no new dependency | Hybrid search from the start |
| MEM-D3 | Automatic extraction | Not in the first version; later, opt-in per person | On by default in private channels |
| MEM-D4 | Private memory in shared channels | Never, except an explicit share of one record | Let the agent use "harmless" preferences everywhere |
| MEM-D5 | Retention | Expiry in §3.2; backups 14 days; source removal honoured within 24 hours | Keep until deleted |
| MEM-D6 | Who can delete | Author, person concerned, and operator | Author and operator only |
| MEM-D7 | Hosted models and memory | A second, separate opt-in by the person | Covered by the operator's existing opt-in |
| MEM-D8 | Where the first store is built | In Personal, extracted later | In the library now |
| MEM-D9 | RPG | Keeps its own store for good | Move to the shared store after its rewrite |

## 12. Contract changes requested

1. **Memory record (§2):** replace "Scope and audience" with **home** (a scope or a person), and add **basis**, subject and `floor`. No numeric confidence.
2. **Audience (§5):** define "subset" as what is structurally certain: a whisper or net inside its own channel. Comparing two channels' members isn't enough, because they change.
3. **Audience key:** one canonical text form in `core` (sorted principal ids for whispers and nets). This is the same request as #8's stable text form for `Scope`.
4. **`Transport.Event`:** also return edited and removed state. Needed for §3.8, and cheap to add in #11.
5. **State file (§4):** when memory is on, open with `secure_delete`, let a feature join the `ResetCursor` transaction, and expire the pre-upgrade backup from #13, since it would contain memory. #13's "no message text" test still applies with memory off.
6. **One store per trust domain:** state that an application serving both a person and a community must run as two processes. ARCHITECTURE invariant 5 already requires separate stores.
7. **Work (#8): no new field or Origin.** Correct [autonomy §9](autonomy.md), which calls consolidation an operator task: it is a person-owned task (§3.7). Also state that code-only housekeeping may run from the timer without Work, reading ids and message state but no text.
8. **Prompt order (#7): accepted**, with recalled memory in step 4. The `note` kind in the example profile should be `fact`.

## 13. Coverage of epic #5

| Epic item | Where |
|---|---|
| Kinds; provenance, timestamps, confidence, visibility, expiry, revision, supersession | 3.2, 3.3, 3.5 (basis replaces numeric confidence) |
| Structured, full-text, vector and hybrid compared; tenant-aware index; bounded context; under 100 ms | 3.6, 4, 6 |
| Extraction, deduplication, contradiction, decay, summaries, promotion, budgets | 3.2, 3.6, 3.7, 6 |
| Scope model, enforcement before retrieval and at delivery, explicit grants | 3.4 |
| Consent, retention, inspect, edit, delete, export, revocation, propagation, audit | 3.4, 3.5, 3.8 |
| Voice transcripts | 3.8; details in #6 |
| RPG integration without replacing its store | 2, 3.5, MEM-11 |
| Architecture, data model, lifecycle, authorization matrix, alternatives | 3, 4 |
| Synthetic evaluation corpus | 7 (designed); MEM-3 (built later) |
| Benchmark plan and results; mock and real kept apart | 6, 7. Retrieval measured; consolidation and a four-vCPU server estimated only |
| Consent and control UX, with denial and revocation | 3.8 |
| Consumer plan; restart, concurrency, replay, isolation and RPG tests | 7, 10 |
| Threat model reviewed, owner approval | 8, 11; the review is still to do (MEM-1) |
