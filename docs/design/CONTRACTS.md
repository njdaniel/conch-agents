# Shared contracts for the future epics

**Status: draft, not approved, nothing built.** These rules keep the designs for [memory](memory.md), [voice](voice.md), [identity](identity.md), [autonomy](autonomy.md) and [multi-agent](multi-agent.md) compatible. Where a design disagrees with this page, this page wins. Milestones 1 and 2 don't depend on it; §9 lists small requests to them.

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
| **Scope key** | One canonical text form for `Scope`, used in every table. Whispers and nets use sorted principal ids | M1 |
| **ProfileRef** | (profile id, revision, hash). A profile holds persona, style and *requested* capabilities. It never grants anything | #7 |
| **Origin** | Why work started, with a unique key (§3) | #8 |
| **Work** | One unit of work: Origin, Scope, `for_person`, lineage, Grant, ProfileRef, deadline, budget, state, reason ([autonomy §3.2](autonomy.md#32-work)) | #8 |
| **Task** | A standing definition that creates Work: a schedule or a watch | #8 |
| **Action** | One outside effect of a Work, recorded before it happens | #8 |
| **Grant** | What a Work may do. Only narrows (§4) | #8 |
| **Tool** | A Go function registered at start, denied by default | #8 |
| **Home** | Where a memory lives: one exact Scope, or one person's private channel | #5 |
| **Memory record** | Home, kind, basis, subject, author, sources, history floor, times, supersedes. No numeric confidence | #5 |
| **Delegation** | Work whose parent belongs to another role or agent | #9 |
| **Turn** | Voice session id, turn number, Scope, speaker, start, end, end reason. Its text stays in memory | #6 |
| **Consent to listen** | Person, agent, purpose, destination, granted, withdrawn. Owned by Conch; the library stops when it can't confirm it | Conch, #6 |

## 3. Origins

| Kind | Unique key, with agent and Scope | On restart, unfinished Work |
|---|---|---|
| `message` | Conch message id, the same as the M1 claim | `queued` runs if in time. `running` fails, as in M1 |
| `schedule` | `<task id>/<due time, UTC seconds>` | Queued once more, if no side effect had started |
| `event` | `<task id>/<hash of the source's event key>` | Same as `schedule` |
| `delegation`, same application | `<parent work id>/<sequence>` | Fails |
| `delegation`, between applications | `conch/<delegation message id>`. `parent_id` stays empty | As `message` |
| `voice` | `<voice session id>/<turn number>` | Fails |

**One rule explains the last column: work runs again only if its input can be read again.** Voice transcripts and briefs live only in memory, so that work ends as `failed/interrupted`. A parent waiting for children ends with them. If its root is a schedule or event, the root may be queued once more and starts a fresh tree. Work waiting for an approval keeps waiting, because its exact arguments are stored.

## 4. Authority

```
effective = Conch's grant ∩ operator config (with its highest tier) ∩ Grant of this Work and of every ancestor
```

- Checked in code when an action runs, not only when it is planned.
- Personality, memory, model output, tool results, transcripts, delegated results and other agents' messages are untrusted input. None can add to any term.
- A profile's requests are applied once, when Work is created, and only narrow its Grant.
- A Grant also lists the **model destinations** its content may be sent to and the **most children** it may create. Both only shrink.
- Speech never confirms a task, approves an action or changes a setting.
- **Roles and voices that share a principal are not a security boundary.** A role may hold *fewer* rights than its application, or use a cheaper model the application already allows. Anything that needs more rights, or must be walled off from the others, needs its own principal and process.

## 5. One pipeline

Every Origin takes the same path: claim, limits, bounded context, model, clean, act, finish. No epic adds a second runner, queue, broker or scheduler process.

- **"Once" applies to each Action.** One Work may post more than once, for example to delegate and later to answer. Each post is its own Action. A spoken reply is one Action, though it is cleaned clause by clause.
- **`unknown` is final** for an effect that may have happened. It is never retried.
- **Waiting releases everything:** channel lane, model slot and goroutine, whatever the Origin.
  - *Waiting for approval:* code runs the stored arguments. No model is asked again.
  - *Waiting for children:* a registered code step rechecks authority, validates the results, and may make one new model call that has no tools and can't delegate.
- **Order for the model:** voice, then messages and their children, then background Work. Background Work has its own lane and at most half the daily tokens.
- **Housekeeping** such as expiry and polling runs from the timer in code, without Work. It reads ids, times and states, never a prompt.
- **Cancellation** is a `context.Context` that children inherit.
- **Provider** may offer streaming, as one shared optional method.

## 6. One store and one ledger

One SQLite file per application process holds claims, Work, schedules, budgets and, if the application turns it on, memory. An application that serves both a person and a community runs as two processes with two files.

- One schema version. Each epic adds tables through it.
- One budget ledger: tokens, calls and audio seconds. Voice, consolidation and delegation all charge it, and a child reserves from its parent's remainder.
- A feature may join the `ResetCursor` transaction, to drop what depended on the forgotten messages.
- Once content is stored (reminder text, action arguments, memory), the file uses SQLite's `secure_delete` and FTS5's `secure-delete`, and backups expire.
- Restoring a backup cancels all unfinished Work and Actions and applies the list of deleted memories, before anything runs.

## 7. Audience

- Content is filtered by audience in the query, before a prompt is built. The destination is checked again before delivery.
- Content may move only to the same audience, or to one that is **certain** to be a subset: a whisper or net inside its own channel. Comparing two channels' members isn't enough, because members change.
- Anything wider needs a person with the right to do so to share that exact text.
- A member's history bound applies to memory as well as messages.

## 8. Prompt order

Most stable first, so that local and hosted caches work:

1. Fixed safety rules, the same bytes every time
2. Persona
3. Application rules
4. The per-request boundary nonce, then memory and conversation inside it as untrusted data
5. A one-line persona reminder, then the request

Calls that no person reads, such as extraction, summaries and tool arguments, get no persona.

## 9. Small requests to Milestones 1 and 2

None of these adds a feature. Each is cheap now and awkward later. They need the owner's agreement before anyone changes those issues.

| Issue | Request | For |
|---|---|---|
| [#11](https://github.com/njdaniel/conch-agents/issues/11) | `Reply` takes a struct, `Event` says whether it was edited or removed, and `Scope` has one canonical text form | #5, #8, #9 |
| [#13](https://github.com/njdaniel/conch-agents/issues/13) | Let other tables join the schema version and the `ResetCursor` transaction | #5, #8 |
| [#16](https://github.com/njdaniel/conch-agents/issues/16) | The prompt order in §8: the nonce comes after the fixed rules | #7 |
| [#18](https://github.com/njdaniel/conch-agents/issues/18) | Don't assume that Work holds its channel lane until it finishes | #8, #9 |

## 10. Reference hardware

| Profile | Assumption |
|---|---|
| **CPU server** | 4 vCPU, 8 GiB RAM, SSD, no GPU, shared with `conchd` |
| **Workstation** | 16 threads, 64 GB RAM, RTX 4090 with 24 GB, of which a desktop already uses about 4 GB |

**One chat model is loaded at a time, and everything shares it.** With GPU speech, that is an 8B to 14B model at 4 bits. A 27B model fits only without it, and speech then runs on the CPU.

Figures are marked **[M]** measured by us, **[P]** published, or **[E]** estimated.
