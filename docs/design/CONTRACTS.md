# Shared contracts for the future epics

**Status: accepted as the direction on 2026-12-22, nothing built.** Each step still needs the owner's go-ahead. These rules keep the designs for [memory](memory.md), [voice](voice.md), [identity](identity.md), [autonomy](autonomy.md) and [multi-agent](multi-agent.md) compatible. Where a design disagrees with this page, this page wins. Milestones 1 and 2 don't depend on it; §9 lists small requests to them.

## 1. Already settled

- Go, one in-process library, one process and one Conch credential per application (OD-1, OD-2).
- Conch is the authority for identity, permissions, audiences, delivery and approvals, and works without agents.
- `core.Scope`, `Event`, `Transport`, `Provider` and `State` as in [ARCHITECTURE §5](../ARCHITECTURE.md#5-interfaces).
- Claim before acting; never retry a post. Never log message text, prompts or secrets.
- A feature moves into the library when two applications need it, or when leaving it out would make each application re-implement a security control.
- Model servers that the operator runs, such as Ollama or a local speech server, are allowed. They hold no Conch credential, and the library never starts them.

## 2. Types

| Contract | Definition | Owner |
|---|---|---|
| **AgentRef** | (instance, community, principal id), from Conch's `whoami`. The only agent identity used for authority | M1 |
| **PersonRef** | (instance, community, principal id) of a human. The same person in two communities is two PersonRefs | M1 |
| **Scope key** | One canonical text form for a channel and audience: `channel`, `net:<net id>`, or `whisper:<sorted principal ids>`. A net is never keyed by its members, because they change. Server and community are stored once per file (§6) | M1 |
| **ProfileRef** | (profile id, revision, hash). A profile holds persona, style and *requested* capabilities. It never grants anything | #7 |
| **Origin** | Why work started, with a unique key (§3) | #8 |
| **Work** | One unit of work: Origin, Scope, `for_person`, lineage, Grant, ProfileRef, deadline, budget, state, reason ([autonomy §3.2](autonomy.md#32-work)) | #8 |
| **Task** | A standing definition that creates Work: a schedule or a watch | #8 |
| **Action** | One outside effect of a Work, recorded before it happens | #8 |
| **Grant** | What a Work may do. Only narrows (§4) | #8 |
| **Tool** | A Go function registered at start, denied by default | #8 |
| **Home** | Where a memory lives: one exact Scope, or one person's private channel. A net's home also stores who was in it, monitors included, and is readable only while its members are a subset of those | #5 |
| **Memory record** | Home, kind, basis, subject, author, sources, history floor, times, supersedes. No numeric confidence | #5 |
| **Delegation** | Work whose parent belongs to another role or agent | #9 |
| **Turn** | Voice session id, turn number, Scope, speaker, **who was present**, start, end, end reason. Its text stays in memory | #6 |
| **Consent to listen** | Person, agent, purpose, destination, granted, withdrawn. Owned by Conch; the library stops when it can't confirm it | Conch, #6 |

## 3. Origins, deadlines and restart

| Kind | Unique key, with agent and Scope | Unfinished Work with no side effect, after a restart |
|---|---|---|
| `message` | Conch message id, the same as the M1 claim | `queued` runs if in time. `running` fails, as in M1 |
| `schedule` | `<task id>/<due time, UTC seconds>` | Queued once more |
| `event` | `<task id>/<hash of the source's event key>` | Queued once more |
| `delegation`, same application | `<parent work id>/<sequence>` | Fails, with its waiting parent |
| `delegation`, between applications | `conch/<delegation message id>`. `parent_id` stays empty | As `message` |
| `voice` | `<voice session id>/<turn number>` | Fails |

**Work runs again only if its input can be read again.** Transcripts and briefs live only in memory. If a failed tree's root is a schedule or event, the root may be queued once more and starts new children. Sequence numbers are never reused within a Work, so attempt 2 continues from the highest.

**Recovery looks at Actions before it looks at the table above:**

| Found | Result |
|---|---|
| Any Action `started` | Action and Work become `unknown`. Never repeated |
| Approval waiting or granted, Action not started | Work goes back to `waiting`, and the approval is checked again |
| Approval requested, but no id received | Action `cancelled`, Work `failed` |
| Every Action `succeeded` | Work becomes `done`, reason `interrupted`. Never run again |
| Some succeeded, others failed or were cancelled | Work becomes `failed`. Never run again, and the notice says which finished |
| An Action was `denied` or `expired` | Work `failed`. Never run again |
| No side effect | The table above |

The M1 claim becomes `replied` if a reply was posted, and `failed` otherwise. Each interrupted Work may post one short notice written by code, as its own Action.

**Deadlines.** The clock starts when Work starts running, and again for attempt 2. While queued, a message is limited by the trigger age limit, and a task's Work by its grace period. A Work's `deadline` limits running and waiting for children. While it waits for approval, only the Action's `expires_at` applies. Once approved, the stored action gets its own short time limit. The Grant must last at least as long as the approval.

## 4. Authority

```
effective = Conch's grant ∩ operator config (with its highest tier) ∩ Grant of this Work and of every ancestor
```

- Checked in code when an action runs, not only when it is planned. The current profile's requests are checked again then too.
- **Two things create a root Grant:** operator config, or a person's confirmed command inside limits the operator set.
- Personality, memory, model output, tool results, transcripts, delegated results and other agents' messages are untrusted input. None can add to any term.
- Profile requests are a different type from a Grant. They only narrow one.
- A Grant also lists the most children it may create. It only shrinks.
- **Roles and voices that share a principal are not a security boundary.** A role may hold *fewer* rights than its application, or use a cheaper model the application already allows. Anything that needs more rights, or must be walled off from the others, needs its own principal and process.

**Where content may be sent.** A Grant lists allowed model destinations, and so does each memory, transcript and delegated result. A provider call is allowed only for a destination in the Grant **and** in every piece it includes. Other pieces are left out before the prompt is built. Reading a restricted piece restricts whatever is made from it. Recent messages from people stay under the operator's opt-in alone, as [SECURITY §6](../SECURITY.md#6-hosted-models-and-consent) says today. **The agent's own posts keep the limits of the Work that made them:** Work stores its final list of destinations, and own posts that this model may not receive are left out. If that Work row has expired, the post counts as local only. A person quoting the answer remains a residual risk. A record about someone else needs that person's acceptance as well as its author's.

**Commands that create, widen, resume or delete** count only as a **thread reply to the agent's own proposal**, naming the id and revision shown there, from the same person, who isn't a guest. (A guest may confirm one thing: forgetting their own data. The proposal shows a guest only the number of records. The one case where *another* person confirms is a shared note, in the table below.) A webhook can post under a person's id and nothing marks it, but today it can't post in a thread. A live test pins that behaviour. Commands that only reduce, such as `stop`, `pause` and `memory off`, work anywhere.

A record's owner is its author or the person it is about.

**"Here" means this exact Scope.** Commands list and act only on what belongs to the Scope they were written in, and the answer stays there. The operator, and an owner in their own private channel, may reach their other Scopes by id.

**A webhook that posts as a person can't be told apart from them outside a thread.** So outside a thread it can use only the reducing commands, and `remember` as a candidate.

| Command | Task or record owner | Operator | Other member | Guest | Agent, speech, or a webhook under its own agent principal |
|---|---|---|---|---|---|
| `stop`, `pause` | Yes | Yes | Yes, for work that posts in this channel | Own request only | Never |
| See tasks and history here | Yes | Yes | Yes | No | Never |
| Create, `confirm`, `change`, `resume`, `run`, `delete` a task | Yes, in the thread | Pause and stop only | No | No | Never |
| `memory on`, `memory allow`, `forget` | Yes, in the thread | May delete | No | `forget` own only, in the thread | Never |
| `memory off` | Yes | Yes | – | Yes | Never |
| `remember` | Active at once in the agent's thread. Elsewhere a candidate, confirmed in the thread | – | The same | No | Speech: a candidate only |
| `confirm` someone else's shared note | Never its author | – | Yes, only in the thread that shows that note's exact text | No | Never |
| `fix` | Yes, in the thread | – | No | No | Never |
| `memory deny` | Yes, anywhere | – | – | Yes | Never |
| `style` | – | – | Any non-guest, for themselves | No | Never |
| `export` | Yes, only to their private channel | – | No | No | Never |
| See memory here | Yes | Yes | Yes, within their history bound | No | Never |

### Approvals

- Only Work with a **channel-wide** Scope may ask for one, because Conch shows approvals to the whole channel. The approval **always shows every argument**. If those may not go to that channel, or to the ntfy server Conch is set up with, the Action is refused. An agent can't see Conch's ntfy setting, so the operator lists the channels that may carry approval text. There is no "generic text" version.
- Approver ids are listed in operator config. A required person counts only if **their own** decision chose the approve option.
- The approve option's id carries a prefix of the digest, and the decision must return exactly that. This holds even if Conch reuses an approval id after a restore.
- A person may approve their own request in their own private channel. In a shared channel someone else must (AUT-D9).
- At most 3 approvals wait per person.

## 5. One pipeline

Every Origin takes the same path: claim, limits, bounded context, model, clean, act, finish. No epic adds a second runner, queue, broker or scheduler process.

- **"Once" applies to each Action.** One Work may post more than once, for example to delegate and later to answer. Each post is its own Action. A spoken reply is one Action, though it is cleaned clause by clause.
- **`unknown` is final** for an effect that may have happened. It is never retried.
- **Events start in order. Waiting releases everything:** channel lane, model slot and goroutine.
  - *Waiting for approval:* code runs the stored arguments. No model is asked again.
  - *Waiting for children:* a registered code step rechecks authority, validates the results, and may make one new model call that has no tools and can't delegate.
- **Fixed stop commands are recognised when read, before the lane,** so a slow model call can't delay them.
- **One model gate per process.** Voice goes first, then messages and their children, then background Work, which has its own lane. Voice may cancel a background call. The cancelled call is charged and run once more in the same Work, and isn't interrupted a second time. Two applications on one GPU can't see each other's queue, so this order doesn't hold between them.
- **A watch isn't housekeeping.** Before each poll, code checks the task's state, its Grant chain, operator config and its owner's membership. A poll counts as a tool read.
- **Housekeeping** such as expiry runs from the timer in code, without Work. It reads ids, times and states of our own records and their source messages. It never sends anything to a model or an outside service.
- **Cancellation** is a `context.Context` that children inherit. The trigger message is read again before acting, because polling doesn't show removals.
- **Provider** may offer streaming, as one shared optional method.

### Default limits [E]

| | Tokens | Time | Other |
|---|---|---|---|
| Reply to a message | Operator's setting (M1) | Operator's setting | |
| Background Work | 8,000 in, 1,000 out | 5 min; 15 on the CPU server | At most half the daily cap |
| Work with children, whole tree | 20,000 in and out | 120 s if a person waits, otherwise 15 min | Depth 1, 3 at once, 6 in all |
| Voice turn | 2,500 in, of which 300 memory; 60 out | 30 s | |
| Approval | – | 1 hour | 3 waiting per person |
| One person, per day | A quarter of the daily cap in shared channels | – | Guests can't delegate, create tasks or write memory |

## 6. One store and one ledger

One SQLite file per application process holds claims, Work, schedules, budgets and, if the application turns it on, memory. An application that serves both a person and a community runs as two processes with two files.

- **Schema versions are kept per component**, in a table, so an application's own tables and the library's can change separately. The library can also open its tables in a database that the application supplies, which RPG needs.
- Server and community are recorded once per file. An offline, operator-only `rebind` command can later move a file when Conch moves an instance or community (ADR-024).
- One budget ledger: tokens, calls and audio seconds. Everything charges it, and a child reserves from its parent's remainder.
- **Reply text isn't stored.** A post keeps its digest and destination. Full arguments are kept only for an Action waiting for approval, and erased when it ends.
- Once content is stored (reminder text, waiting arguments, memory), the file uses SQLite's `secure_delete` and FTS5's `secure-delete`, and backups expire after 14 days.
- **Deleting a memory follows it.** Work, Actions and tasks record the memory ids they used. Deleting one cancels unfinished Work and Actions that used it, and flags the task. Approval text already sent to Conch or ntfy can't be recalled, and the answer says so.
- **Restoring a backup** pauses every task, revokes every Grant that isn't from operator config, turns memory consent off, removes every accepted destination except local models, applies the list of deleted memory **and task** ids before anything runs, cancels unfinished Work, and counts today's budget as spent. A generation number kept in a separate file detects most undeclared restores, and the agent then waits for the operator. Copying back both files defeats it.
- Record ids are never reused.

## 7. Audience

- Content is filtered by audience in the query, before a prompt is built. The destination is checked again before delivery.
- Content may move only to the same audience, or to one that is **certain** to be a subset: a whisper or net inside its own channel. Comparing two channels' members isn't enough, because members change.
- Anything wider needs a person with the right to do so to share that exact text.
- A member's history bound applies to memory as well as messages. **Work without an asker,** such as a scheduled digest, uses the strictest bound of everyone who can read the destination.
- A task with a private destination posts only while the members are exactly that person and the agent.
- **Shared memory** helps only its author until another non-guest member confirms it.
- **Voice.** A person speaking to an agent is speaking to the channel room as well, and the consent text says so. Their client mutes room playback while the agent's talk key is held, so other people's voices aren't picked up. A turn enters a later prompt only if everyone now present was there. Posting a text answer to a spoken question needs the speaker's agreement.
- **When a person leaves:** membership is checked when Work starts, before each Action and in a daily sweep. *Not a member* pauses their tasks, cancels their waiting Work, clears pending memory work and starts the 30 days until their memory is deleted. Only the operator is told. *No answer from Conch* means wait and retry within the task's grace period.

## 8. Prompt order

Most stable first, so that local and hosted caches work:

1. Fixed safety rules, the same bytes every time
2. Persona
3. Application rules
4. The per-request nonce, named in the system prompt before any untrusted text
5. Memory and conversation, inside tags with that nonce
6. A one-line persona reminder written by code
7. The person's request, **inside its own tag with the same nonce**

Calls that no person reads, such as extraction, summaries and tool arguments, get no persona.

## 9. Small requests to Milestones 1 and 2

None of these adds a feature. Each is cheap now and awkward later. The owner agreed to all four on 2026-12-22.

| Issue | Request | For |
|---|---|---|
| [#11](https://github.com/njdaniel/conch-agents/issues/11) | `Reply` takes a struct and `Handle` returns one, `Event` says whether it was edited or removed, and the Scope key follows §2 (`net:<net id>`) | #5, #8, #9 |
| [#13](https://github.com/njdaniel/conch-agents/issues/13) | Schema versions per component, tables in a supplied database, server and community stored once, and a hook into `ResetCursor` | #5, #8, RPG |
| [#16](https://github.com/njdaniel/conch-agents/issues/16) | The prompt order in §8 | #7 |
| [#18](https://github.com/njdaniel/conch-agents/issues/18) | Recognise fixed stop commands before the lane, and don't assume Work holds its lane until it finishes | #8, #9 |

## 10. Reference hardware

| Profile | Assumption |
|---|---|
| **CPU server** | 4 vCPU, 8 GiB RAM, SSD, no GPU, shared with `conchd` |
| **Workstation** | 16 threads, 64 GB RAM, RTX 4090 with 24 GB, of which a desktop already uses about 4 GB |

- **One chat model is loaded at a time, and everything shares it.** With GPU speech, that is an 8B to 14B model at 4 bits. A 27B model fits only without it, and speech then runs on the CPU.
- **CPU server speed for a 4B model: 30 prompt and 8 output tokens per second [E].** Weak published figures range from 24 to 42 and from 6 to 11. Every design uses these two numbers until someone measures.

Figures are marked **[M]** measured by us, **[P]** published, or **[E]** estimated.
