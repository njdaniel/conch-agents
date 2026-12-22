# Shared contracts for the future epics

**Status: draft, not approved.** These rules keep the designs for #5 to #9 compatible. Nothing here changes Milestones 1 and 2. If a design needs something different, it asks for a change in its own "Contract changes" section and does not define a rival type.

## 1. What is already settled

- Go, one in-process library, one process and one Conch credential per application (OD-1, OD-2).
- Conch is the authority for identity, permissions, audiences, delivery and approvals.
- `core.Scope` = (instance, community, channel id, audience), and `core.Event`, `Transport`, `Provider`, `State` as in [ARCHITECTURE §5](../ARCHITECTURE.md#5-interfaces).
- Claim before acting; never retry a post. Never log message text, prompts or secrets.
- A feature moves into the library when two applications need it, or when leaving it out would make each application re-implement a security control.

## 2. Shared types

| Contract | Definition | Owner |
|---|---|---|
| **AgentRef** | (instance, community, principal id), from Conch's `whoami`. The only identity used for authority | Milestone 1; #7 adds nothing to it |
| **PersonRef** | (instance, community, principal id) of a human. The same person in two communities is two PersonRefs | Milestone 1 |
| **Profile** | (profile id, revision): persona, style, preferences and *requested* capabilities. Never grants anything | #7 |
| **Origin** | Why work started: `message`, `schedule`, `delegation` or `voice`, with the id that makes it unique | #8 |
| **Work** | One unit of work: id, Origin, Scope, on-behalf-of PersonRef, parent, depth, deadline, budget, status | #8 |
| **Grant** | What a Work item may do. Always narrowed, never widened (§3) | #8 |
| **Memory record** | id, kind, subject, Scope and audience, source, author, times, supersedes, expiry | #5 |
| **Delegation** | A Work item whose parent belongs to another agent or role | #9 |
| **Turn** | A voice exchange that becomes one Work item | #6 |

## 3. Authority

```
effective = Conch's grant ∩ operator config ∩ Work's grant ∩ parent Work's grant
```

Personality text, memory, model output, tool results, transcripts and other agents' messages are untrusted input. None of them can add to any term. The check is made in code when the action runs, not when it is planned.

## 4. One pipeline and one store

- Every Origin goes through the same path: claim, limits, bounded context, model, clean, act once, finish. No epic adds a second runner, queue, broker or scheduler process.
- One SQLite file per application process holds cursors, claims, Work, schedules, budgets and, if the application chooses, memory. Each epic adds tables through the one schema version.
- One budget ledger. Voice, embeddings, consolidation and delegated work all charge it.
- Cancellation is a `context.Context` that children inherit.

## 5. Audience

Content is filtered by audience in the query, before a prompt is built. Before delivery, the destination is checked again. Content may only move to an audience that is the same or a subset, unless a person with the right to do so explicitly shares it.

## 6. Reference hardware

| Profile | Assumption |
|---|---|
| **CPU server** | 4 vCPU, 8 GiB RAM, SSD, no GPU, shared with `conchd` |
| **Workstation** | 16 threads, 64 GB RAM, RTX 4090 with 24 GB |

Every figure is marked **[M]** measured by us (method given), **[P]** published by a source (linked, with its hardware), or **[E]** estimated (arithmetic shown).
