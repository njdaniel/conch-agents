# Architecture

**Status: accepted on 2026-12-22.** The parts of Milestone 1 are built, except the optional Anthropic provider. So are the real Conch transport and the reference agent of Milestone 2. Its optional presence and cancel, and everything later, aren't. The owner's decisions are in [DECISIONS.md](DECISIONS.md).

Sources are pinned: Conch at [`90e9dde`](https://github.com/njdaniel/conch/tree/90e9dde220b517eb9ecb58e323320be0ae1c2399) and Conch RPG at [`91dc2a3`](https://github.com/njdaniel/conch-rpg/tree/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0), both read on 2026-12-21.

## 1. Summary

Conch Agents is a **library that an agent application imports**. It is written in **Go** ([OD-1](DECISIONS.md#od-1-language-go)). It handles what every Conch agent has to get right: reading events, deciding whether it was addressed, answering at most once, calling a model within limits, and posting safely. The application supplies the behaviour.

- It is not a server, daemon, broker or hosted service.
- It adds nothing that Conch needs in order to run.
- It is not a security boundary against the application that uses it. Conch is the authority.

## 2. What exists today

### 2.1 Conch

| Component | State at the pinned commit | Use here |
|---|---|---|
| Agent principals and manifests ([agent-manifest.md](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/agent-manifest.md), [authz.go](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/internal/server/authz.go)) | Built. Capabilities, channel grants and optional rate limits, enforced by the server | The identity and permission model. Never re-implemented |
| REST and WebSocket API ([routes.go](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/internal/server/routes.go)) | Built. Agents may read, post, list members, and use sessions, runs and interventions under their manifest | The first transport |
| Approvals | Built. Agents request and observe them **through MCP only**; the REST approval routes refuse agents ([routes.go](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/internal/server/routes.go)) | Later, through MCP |
| MCP endpoint ([mcp.go](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/internal/server/mcp.go)) | Built | Later, for approvals |
| `conch-adapter` ([internal/adapter](https://github.com/njdaniel/conch/tree/90e9dde220b517eb9ecb58e323320be0ae1c2399/internal/adapter)) | Built. Runs a CLI such as Claude Code or Codex per reply, one channel per process, plus a relay mode | Stays as it is. Its policies are a reference |
| Webhook ingest ([webhook-adapter.md](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/webhook-adapter.md)) | Built | The simplest option for pure notifications, with no agent runtime |
| Server chatbots, [ADR-023](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/adr/ADR-023-server-chatbots.md) | Accepted by merge on 2026-12-15 (its status line still reads "Proposed"). **Only the wire shapes (SB1, [conch#2924](https://github.com/njdaniel/conch/issues/2924)) are merged.** | See 2.3 |
| `conch-bots` worker | **Not built.** Planned as [conch#2927](https://github.com/njdaniel/conch/issues/2927) to [conch#2929](https://github.com/njdaniel/conch/issues/2929) | Not a dependency |
| Multi-community, [ADR-024](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/adr/ADR-024-multi-community-instances.md) | Architecture accepted. Only a spike may follow; building is a later decision | Scope keys allow for it |
| Personal assistant delegation, ADR-020 ([conch#2583](https://github.com/njdaniel/conch/issues/2583)) | Open pull request, not accepted | Not a dependency |

Two wider Conch epics also matter. [conch#2265](https://github.com/njdaniel/conch/issues/2265) (permissions) decides what agents may be granted, and [conch#2956](https://github.com/njdaniel/conch/issues/2956) (extensions and marketplace) may later package applications like these. This project follows both and duplicates neither.

The epics describe `conch-bots` as an existing worker. It isn't one yet, so there is no Go worker code to share.

### 2.2 Conch RPG

RPG is the one working consumer. Its own checks pass at the pinned commit (103 tests passed; the golden mention test was skipped because it needs a Conch checkout).

RPG is Python and the library is Go, so **Share** means *port the behaviour, using RPG's tests as the reference*. The code itself doesn't move.

| Module | Lines | Verdict |
|---|---|---|
| [conch/client.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/conch/client.py), [models.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/conch/models.py) | 304 | **Share**, with the fixes in 2.4 |
| [conch/mentions.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/conch/mentions.py) | 72 | **Share** |
| [conch/fake.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/conch/fake.py) | 123 | **Share** as the in-memory transport |
| [llm/](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/llm/base.py) | 318 | **Share**, with the fixes in 2.4 |
| [engine/ratelimit.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/engine/ratelimit.py), [runner.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/runner.py) | 81 | **Share** |
| [engine/prompting.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/engine/prompting.py) | 110 | **Split.** The nonce envelope is shared; the prompt text, roles and proposal format stay |
| [engine/bot.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/engine/bot.py) | 397 | **Split.** Filter, trigger, claim and post are shared; audience, commands and proposals stay |
| [config.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/config.py) | 440 | **Split.** Endpoint and secret-file checks are shared; campaigns, modes and DM rosters stay |
| [memory/](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/store.py) | 1,154 | **Stays.** Only the cursor and trigger methods match a shared interface |
| [engine/commands.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/engine/commands.py), [retrieval.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/engine/retrieval.py), [rules/](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/rules/base.py), [prompts.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/prompts.py) | ~850 | **Stays** |

### 2.3 Limits of the planned profiled bots

ADR-023 narrows what an agent *with a bot profile* can do. That suits a configured chatbot. It doesn't suit RPG, Personal or Projects as designed:

| An application needs | A profiled bot, per the [design](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/server-chatbots.md) | Effect |
|---|---|---|
| A channel's member list, to check who can read a DM channel | Members route refused (§2.2) | RPG can't run its secrecy check |
| Its own persistent memory | [`memory`](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/pkg/schema/bot_profile.go) accepts only `none` | RPG and Personal can't declare themselves truthfully |
| To post without being asked: a reminder, a CI alert | Every post must name a trigger (§2.2) | No proactive delivery |
| Private one-to-one conversation | No bots in DMs; the [DM routes](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/internal/server/routes.go) refuse every agent today | A private channel instead |

RPG's [roadmap phase 3](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/docs/ROADMAP.md) assumes it can adopt a bot profile. It can't until Conch designs a path for agents like these. OD-9 asks Conch for one.

### 2.4 Problems not to carry over

Reading RPG's code turned up four things the library should do better. They are not known to have caused harm.

1. **Size limits apply too late.** The Conch client and the provider code check `len(response.content)` after the whole body is in memory. The shared client streams and stops at the limit.
2. **There is no total timeout.** `httpx` timeouts cover each operation, so a server that drips bytes can hold a call open. The shared client adds an overall deadline.
3. **Guests can be answered from history they can't see.** Conch gives a guest's member entry a [`history_after`](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/pkg/schema/testdata/channel-member-v1-guest.json) bound. RPG doesn't read it, so a guest who invokes the bot in a play channel could get an answer drawn from earlier messages. The shared context builder applies the bound (rules in [SECURITY T2](SECURITY.md#t2-leakage-across-users-channels-or-communities)). Guests never entered private channels, so workshop channels aren't affected, and Conch removed guests altogether on 2026-10-30. The bound itself remains in Conch.
4. **Link-local addresses count as local.** That range includes cloud metadata services. Python's `is_private` is also true for `169.254.169.254` and for the IPv6 metadata address `fd00:ec2::254`, and Go's `IsPrivate` is true for the second, so the shared check must exclude link-local, metadata and unspecified addresses explicitly.

## 3. Shape of the system

### 3.1 Repositories

```mermaid
flowchart TB
    subgraph CONCH["conch (AGPL-3.0)"]
        SCHEMA["pkg/schema: wire shapes and fixtures"]
        CONCHD["conchd: identity, permissions, delivery, approvals, audit"]
        BOTS["conch-bots: configured chatbots (planned, Go)"]
        ADAPTER["conch-adapter: CLI runtimes (Go)"]
    end
    subgraph AGENTS["conch-agents (license: MIT)"]
        SDK["Library (Go)"]
        VEC["Conformance vectors"]
    end
    subgraph APPS["Applications, one process and one credential each"]
        RPG["conch-rpg (MIT, Python today)"]
        PROJ["Conch Projects (future)"]
        PERS["Conch Personal (future)"]
        CUSTOM["Custom agents"]
    end
    RPG -.->|"after its Go rewrite"| SDK
    PROJ --> SDK
    PERS --> SDK
    CUSTOM --> SDK
    SDK -->|"REST; WebSocket and MCP later"| CONCHD
    BOTS --> CONCHD
    ADAPTER --> CONCHD
    SCHEMA -.->|"read in CI at a pinned commit, not copied"| VEC
    VEC -.->|"tests"| SDK
```

No arrow leads from Conch to Conch Agents. Applications don't depend on one another.

### 3.2 Dependencies inside an application

```mermaid
flowchart TB
    APP["Application: behaviour, memory, domain rules"] --> RUN["runner"]
    RUN --> CORE["core: events, scope, triggers, limits, prompt envelope"]
    RUN --> T["Transport interface"]
    RUN --> P["Provider interface"]
    RUN --> S["State interface"]
    T --> REST["Conch REST"]
    T --> MEM["In-memory fake"]
    P --> OLL["Ollama"]
    P --> OAI["OpenAI-compatible"]
    P --> ANT["Anthropic"]
    P --> MOCK["Mock"]
    S --> SQL["SQLite"]
    S --> OWN["The application's own tables"]
    REST --> H["bounded HTTP client (net/http)"]
    OLL --> H
    OAI --> H
    ANT --> H
```

`core` does no I/O and imports nothing outside the standard library. That keeps the security rules easy to test and usable without the runner.

### 3.3 Relationship to `conch-bots`

| | `conch-bots` (planned in Conch) | Conch Agents |
|---|---|---|
| For | An operator who wants a chatbot | A developer writing an agent |
| Behaviour comes from | A profile and a system prompt | Code |
| Conch identity | A profiled bot | An ordinary agent; profiled later if Conch allows it |
| Memory, domain data | None | Owned by the application |
| Language | Go, in Conch's module | Go, in its own module |

If all you need is a persona that answers mentions, use `conch-bots` once it ships. The reference agent here is an example and a test harness, not an alternative to it. The two share behaviour through conformance vectors, not code.

## 4. Message path

```mermaid
sequenceDiagram
    participant C as conchd
    participant T as Transport
    participant R as Runner and core
    participant S as State
    participant A as Application
    participant M as Model provider
    T->>C: list messages after cursor
    C-->>T: messages this credential may read
    T->>R: normalized events
    R->>R: drop own, agent, removed and scoped messages, then check trigger and age
    R->>S: claim (scope, message id)
    S-->>R: claimed, or already handled
    R->>R: size and rate checks, then bound context to the invoker
    R->>A: invocation
    A->>M: bounded request, after its tokens are reserved in the daily budget
    M-->>A: text and usage
    A-->>R: reply, or nothing
    R->>R: neutralize mentions, strip control characters, cap length
    R->>C: post once, as a thread reply
    R->>S: finish (replied, dropped or failed)
    R->>S: advance cursor
```

**The claim comes before any side effect.** Conch's one-reply-per-trigger index covers profiled bots only, and its API has no idempotency key ([webhook-adapter.md §6](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/webhook-adapter.md)). After a crash or an uncertain post, a reply may therefore be lost, but it is not sent twice. A failed post is never retried.

**Order and cursor.** Events in one channel are handled one at a time, in id order, because votes and approvals depend on order. Different channels run concurrently. The cursor moves past an event only when it was judged irrelevant or its claim is stored:

- a temporary failure *before* the claim (Conch or the state store is unavailable) leaves the cursor in place, and the channel backs off and tries again;
- any failure *after* the claim finishes the event as `failed` and moves on;
- an event that can't be parsed is logged by id and skipped, so it can't block the channel.

**Reading doesn't wait for answering.** Each channel has a reader and a worker. The reader takes messages into a queue, and handles `stop` commands before it: so they end a model call that is still running. The worker answers one message at a time. The cursor passes a message only when everything before it is done, in whatever order that happens, so later kinds of work can wait without holding the channel. [core/commands.go](../core/commands.go) says who may stop whose request.

**After a restore.** If Conch confirms that the last message read is gone and only older ones are left, the server was restored from a backup. The claims past that point are forgotten, because the ids will be used again. Messages posted between the restore and its discovery, usually within a minute, aren't answered. A restore isn't noticed if the channel has already grown past the old position.

**First start.** A channel with no stored cursor starts after its newest message, so nothing from before is answered.

**A transport must not hide what it can't read.** It reports such a message as an event with only its id. The loop guard treats that as a gap; it can't see a message that is silently missing.

## 5. Interfaces

The code is in [core/types.go](../core/types.go) and [core/errors.go](../core/errors.go), whose comments are the reference. These are the parts other packages implement:

```go
package core

type Scope struct {
	Instance  string // normalized server origin
	Community string // "default" until Conch serves more than one
	ChannelID int64  // never the channel name, which can change
	Audience  Audience // "channel", "net:<id>" or "whisper:<sorted ids>"
}

type Transport interface {
	Identity(ctx context.Context) (Principal, error)
	Resolve(ctx context.Context, channelName string) (Scope, error)
	Events(ctx context.Context, s Scope, after int64) (Page, error)
	Event(ctx context.Context, s Scope, id int64) (*Event, error) // a thread root
	Recent(ctx context.Context, s Scope, limit int) ([]Event, error)
	Members(ctx context.Context, s Scope) ([]Principal, error)
	Reply(ctx context.Context, to Event, r Reply) (int64, error)
}

type Provider interface {
	Identity() ProviderIdentity // adapter, endpoint, model, hosted or local
	Chat(ctx context.Context, r ChatRequest) (ChatResponse, error)
}

type State interface {
	Cursor(s Scope) (id int64, ok bool, err error)
	SetCursor(s Scope, id int64) error
	ResetCursor(s Scope, id int64) error
	Claim(s Scope, id, threadRootID int64) (fresh bool, err error)
	Finish(s Scope, id int64, o Outcome, replyID int64) error
	RepliedInThread(s Scope, threadRootID int64) (bool, error)
}

type Agent interface {
	Handle(ctx context.Context, in Invocation) (Result, error) // a zero Result means no reply
}
```

Design notes:

- **`State` follows semantics RPG already proved** ([store.py](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/src/conch_rpg/memory/store.py)), including its outcomes `replied`, `dropped` and `failed`. RPG keys its tables by channel *name* alone, which would let a recreated channel, or another server, inherit old cursors and claims. The library keys by the whole scope. It also records the server, the agent's id and each channel's name and id, and refuses to start if they no longer match.
- **Whoever implements `State` must keep a second process out.** The SQLite version locks its file, and stops working if the connection that holds the lock is closed. If it is given the application's own database instead, the application must provide the lock.
- **`ResetCursor` also forgets claims past the new position**, as RPG's does, because those message ids may be reused after a restore.
- **Conch addresses channels by name**, but ids are what stay true. The transport resolves names through `GET /v1/channels`, and stops handling a channel if a message or a fresh lookup shows a different id.
- **`Transport.reply` takes the event being answered**, not a channel. A reply always goes to the trigger's thread and audience. Posting without a trigger is deliberately missing until M4.
- **Missing information is never permission.** The zero value of every kind is invalid. An unknown model location counts as hosted. A guest whose history bound is missing or zero sees nothing (`Principal.CanSee`).
- **Storage uses `Scope.Key()` or its parts.** It escapes names, so two scopes can't share a key. A malformed scope has no key. The SQLite version stores the server and community once per file, refuses any other, and keeps the rest of the key, channel id and audience, in each row.
- **Names and text stay out of logs by default.** Types that hold them print only ids and sizes, and leave the text out of JSON.
- **Errors come from closed sets** and never carry tokens, prompts or message text. They have no field that could. Provider errors keep the six kinds that ADR-023 and RPG share: `timeout`, `rate_limited`, `auth`, `refused`, `bad_response`, `unavailable`.
- **Cancellation** uses the `context.Context`, triggered by shutdown, a deadline, or a Conch `cancel` intervention once B5 lands. A model call already sent can't be recalled; its output is discarded.
- **Whispers and nets are ignored by default**, as RPG does today. An application that opts in replies in kind. A whisper's context is the same whisper group. A net's context is empty, because Conch fixes a net message's readers when it is posted and doesn't say who they were, so a later member could otherwise be shown older messages.
- **Unknown fields are tolerated** and missing required ones are errors, because Conch adds fields over time.

## 6. What goes where

| Capability | First framework (M1–M3) | Later, when a second consumer needs it | Application |
|---|---|---|---|
| Identity and lifecycle | Check the credential is an agent; start, stop, one process per state file | Presence through sessions and runs (B5) | Provisioning choices |
| Transport | Conch REST polling, in-memory fake | `/v2/ws`; the profiled-bot contract | Other chat systems |
| Events and triggers | Mentions, replies in threads that began by invoking the agent, command prefix, loop guard, age limit | | Meaning of commands |
| Models | Mock, Ollama, OpenAI-compatible, Anthropic | Streaming; more providers | Model choice and prompts |
| Context | Bounded recent messages, guest bound, nonce envelope | Summaries | Retrieval, domain context |
| Memory | None. Cursors, claims and token counts only | A shared interface, extracted from two working stores | All content |
| Tools and MCP | None. Models get no tools | Deny-by-default registry, approvals through MCP | Which tools, and their policy |
| Scheduling, proactive posts | None | Shared scheduler and outbox after M4 | First versions, in the app |
| Multi-agent | Agents ignored by default | Bounded delegation (M6) | |
| Personality | System prompt from operator config | | Everything else |
| Observability | Redacted structured logs, token counts | Metrics export | Domain audit |
| Voice | None | After Conch's voice decision ([conch#2937](https://github.com/njdaniel/conch/issues/2937)) | |

**Rule for adding to the framework:** a feature moves in when two applications have working versions of it, or when leaving it out would make each application re-implement a security control.

## 7. Responsibility matrix

**O** owns and enforces. **S** supports. **–** not involved.

| Concern | Conch | Conch Agents | Conch RPG | Personal / Projects |
|---|---|---|---|---|
| Identity, credentials, revocation | **O** | S: refuses human credentials | – | – |
| Channel, community and guest access | **O** | S: narrows further, never widens | S | S |
| Message delivery and history | **O** | S | – | – |
| Approval decisions and their audit | **O** | S (later) | – | S |
| Executing an approved action inside Conch | **O** | S (later) | – | – |
| Executing an approved external action | – | S (later): checks the approval, runs once | – | **O** |
| Diagnostics and token accounting | S: audit log, runs | **O**: redacted logs, counts | S | S |
| Wire shapes | **O** | S: mirrors and tests | – | – |
| Configured chatbots, bot profiles | **O** | – | – | – |
| Once-only replies, ordinary agents | – | **O** | S: stores claims | S |
| Once-only replies, profiled bots | **O** (planned) | S | – | – |
| Trigger and loop rules | S: rate limits | **O** | S: configures | S |
| Model calls, keys, limits | – | **O** | S: configures | S |
| Consent for hosted models, ordinary agents | – | **O**: refuses unless opted in | S: tells the table | S |
| Campaigns, canon, votes, dice, DM/player secrecy | – | – | **O** | – |
| Personal memory, reminders | – | – | – | **O** (Personal) |
| GitHub access and policy | – | – | – | **O** (Projects) |
| Process supervision, host security | – | S: documentation | S | S (the operator owns it) |

## 8. Invariants

1. `conchd` never depends on, starts or waits for Conch Agents.
2. An agent uses its own agent credential. The library refuses to run with a human's.
3. The library never works around a Conch refusal, and never widens an audience.
4. Authority comes from Conch identities and operator configuration, never from message or model text.
5. Memory never crosses a scope unless the application's own policy says so. Personal and community data live in separate stores.
6. Content goes to a hosted model only after an explicit opt-in for that destination.
7. RPG's rules stay in RPG. The library has no concept of a campaign, canon or a DM.
8. Everything works offline with the fake transport and the mock provider.
