# Roadmap

**Status: plan accepted on 2026-12-22.** The owner started Milestone 1 the same day and Milestone 2 on 2026-12-23. Each later milestone starts when the owner says so.

| Milestone | Result | Depends on |
|---|---|---|
| 0 | Architecture, threat model, Go vs Python benchmark, decisions | – |
| 1 | A library that works offline and with a local model | OD-2 to OD-6, OD-8, OD-10, OD-12 |
| 2 | A reference agent on a real, disposable Conch | M1 |
| 3 | RPG rewritten in Go on the library | **Later.** M2 release; best after M4 has proved the library |
| 4 | Small Projects and Personal applications | M2; owner approval of each. **Doesn't wait for M3** |
| 5 | Shared memory, scheduling, tools and proactive posts | Working versions from M4 |
| 6 | Multi-agent, voice, hosting study | M5 and Conch decisions |

## Milestone 0: Decisions

- **Deliverables:** this documentation (drafted), and the matched Go vs Python benchmark in [#2](https://github.com/njdaniel/conch-agents/issues/2) ([runtime results](benchmarks/go-vs-python.md) done; coding-agent productivity comparison **not run**; the owner chose Go without it).
- **Accept when:** the benchmark is published, the owner has answered OD-1 to OD-12, and the decisions are recorded as accepted or changed.
- **Security gate:** independent review of the threat model.
- **Tests:** every cited file exists at its pinned commit; diagrams render; both benchmark prototypes pass the same conformance checks before they are measured.

## Milestone 1: Library

- **Deliverables:** package, core rules, state, providers, fake transport, runner, conformance vectors.
- **Accept when:**
  - an example agent builds as a single static binary, and runs with no network, Conch or model;
  - the same agent runs against a local Ollama;
  - every framework control in [SECURITY.md](SECURITY.md) that applies to M1 has a test.
- **Security gate:** review of triggers, claims, prompt envelope and provider HTTP.
- **Tests:** injection, scope isolation, guest bound, loops, crash at each step, cancellation, limits, redaction, hostile provider responses, all under the race detector.

## Milestone 2: Reference agent on Conch

- **Deliverables:** REST transport, disposable `conchd` harness, reference agent, optional presence and cancel, setup guide, first tagged release.
- **Accept when**, against a real `conchd`:
  - an explicit mention gets exactly one thread reply, including across a restart;
  - unrelated channels are refused, and whispers are not answered;
  - a revoked credential stops the agent;
  - Conch works normally with the agent stopped.
- **Security gate:** full review before the release.
- **Tests:** positive and negative end-to-end runs with a minimal manifest; fixture tests at the pinned commit; a measurement of library overhead and memory use.

## Milestone 3: RPG rewrite in Go (later)

The owner chose to rewrite RPG later. Until then **the Python version stays in use and is maintained as it is**. Work happens in conch-rpg under its own rules, starting with an architecture decision there.

- **Deliverables:** a Go RPG on a pinned library release, able to use an existing campaign database.
- **Accept when:** every mode, command and audience rule behaves as in Python; an existing campaign opens with nothing lost; both versions have run on copies of the same campaign and agree; going back to Python has been exercised.
- **Security gate:** RPG owner sign-off; full review of DM/player secrecy, canon approval and votes.
- **Tests:** RPG's existing test cases ported first, then used to check the Go version; its `scripts/integration/` run; new guest-bound tests.

**Reversal point:** the Python version is retired only after the Go one has been in regular use.

## Milestone 4: Two small applications

Each gets its own repository, after approval.

- **Projects:** answers questions about one repository and summarizes CI, with a read-only GitHub credential. It makes no external writes. Simple CI alerts can use Conch webhooks and need no agent.
- **Personal:** one person, one private channel, notes they can view and delete, and reminders. Scheduling is implemented inside the application. It acts as its own agent, never as the person.
- **Accept when:** each is in regular use, and what was duplicated between them is written down. The first one built is also the library's first real proof.
- **Security gate:** a threat model for each application. Unprompted posts go only to the channel the person chose.
- **Tests:** private data never reaches another channel; reminders fire once across restarts; the GitHub credential can't write.

> **Draft designs for Milestones 4 to 6** (memory, voice, personality, autonomy, multi-agent) are in [design/README.md](design/README.md). The owner accepted them as the direction on 2026-12-22. Each step still needs a separate go-ahead, and this page stands until then.

## Milestone 5: Shared advanced features

Extracted from M4, not designed in advance. Each is a separate owner decision.

- **Deliverables, as justified:** memory interface with isolation, retention and deletion; durable scheduler; outbox for proactive posts; deny-by-default tool registry; approval helper over Conch MCP.
- **Accept when:** at least two applications use each feature and their own version is gone.
- **Security gate:** design and threat-model update before code. Any Conch approval-path change follows Conch's process and is merged by its owner.
- **Tests:** isolation between people and communities; poisoned memory; a scheduled task across a crash and clock change; the full approval chain from request to audit.

## Milestone 6: Later possibilities

- **Multi-agent:** bounded delegation with depth, turn and cost limits. A delegate never gets more access than the agent that called it.
- **Voice:** waits for Conch's voice-bot ADR ([conch#2937](https://github.com/njdaniel/conch/issues/2937)) and its server-enforced consent.
- **Managed hosting:** a feasibility study only. One isolated worker per trust domain.
- **Deliverables:** a written proposal for each before any code.
- **Accept when:** the owner approves a proposal.
- **Security gate:** separate review for each.
- **Tests:** defined in each proposal.

## Issue hierarchy

M1 and M2 are filed as sub-issues of [#1](https://github.com/njdaniel/conch-agents/issues/1); the rest are drafts. Each uses Conch's template: context, files, acceptance criteria, required tests, blocked by. Package paths are in the Go module `github.com/njdaniel/conch-agents`.

### Milestone 1

| Issue | Files | Done when | Blocked by |
|---|---|---|---|
| **A1** Module, license, tooling, CI | `go.mod`, `Makefile`, `LICENSE`, CI workflow | `make check` passes locally and in CI, on the two newest Go releases; actions pinned by commit; CI rejects imports from the Conch module, and can check out Conch at a pinned commit for fixture tests | OD-2, 3, 8 |
| **A2** Core types | `core/types.go`, `core/errors.go` | Types from ARCHITECTURE §5; closed error sets; two communities with the same ids never compare equal | A1 |
| **A3** Triggers, mentions, loop guard | `core/triggers.go`, `core/mentions.go`, `vectors/` | RPG's loop cases, ported as vectors, pass with its wider thread rule turned on; the default follows OD-12; matches Conch's golden mention table | A2, OD-12 |
| **A4** State | `state/`, `state/sqlite/` | Once-only under crash tests; cursor rules from ARCHITECTURE §4; second process refused; a different server or recreated channel refused; no message text stored | A2 |
| **A5** Provider interface, bounded HTTP, mock | `provider/`, `provider/mock/`, `internal/boundedhttp/`, `secret/` | Streaming size limit, total deadline, no redirects or proxy, redaction, per-destination hosted opt-in | A2 |
| **A6** Transport interface and fake | `transport/`, `transport/memory/` | Fake reproduces Conch's refusals, guests and one-level threads | A2 |
| **A7** Prompt envelope and output sanitizing | `core/prompt.go`, `core/sanitize.go` | Injection and tag-escape tests pass; all three history-bound rules tested | A2 |
| **A8** Ollama and OpenAI-compatible | `provider/ollama/`, `provider/openai/` | Offline HTTP tests; optional local Ollama run | A5 |
| **A9** Runner, limits, cancellation | `runner/`, `core/limits.go`, `state/budget.go` | Crash, ordering, cancel, rate, budget and outage tests; disclosure command answers without a model call; offline example agent; no leaked goroutines | A3–A7 |
| **A10** Anthropic adapter (optional until M3) | `provider/anthropic/` | Matches RPG's behaviour; refused without the hosted opt-in | A5 |

### Milestone 2

| Issue | Files | Done when | Blocked by |
|---|---|---|---|
| **B1** Conch REST transport | `transport/conch/` | Parses Conch's fixtures; calls only the listed routes; accepts a path prefix | A5, A6 |
| **B2** Disposable `conchd` harness | `internal/livetest/` | Builds a pinned Conch, provisions a minimal agent, cleans up | A1 |
| **B3** Reference agent and end-to-end tests | `examples/reference/`, setup guide | Every M2 acceptance item is automated | A8, A9, B1, B2 |
| **B4** Security review and release 0.1.0 | Changelog, compatibility table | Findings resolved; tag created with owner approval | B3 |
| **B5** Presence and cancel (optional) | `transport/conch/runs.go` | A cancel in Conch stops the call; works without these grants too | B3 |

### Milestone 3, in conch-rpg

Outline only, because this comes later. RPG's own process decides the final split.

| Issue | Change | Blocked by |
|---|---|---|
| **C1** | RPG architecture decision to move to Go; export the Python test cases as language-neutral vectors | Owner starts M3 |
| **C2** | Campaign store in Go, opening existing databases, with cursors and claims carried over | C1, B4 |
| **C3** | Commands, votes, canon approval, audiences and prompts on the library's runner | C2, A10 |
| **C4** | Compare both versions on copies of one campaign, switch over, then retire Python | C3 |

### Order of work

```mermaid
flowchart LR
    A1 --> A2
    A2 --> A3 & A4 & A5 & A6 & A7
    A5 --> A8 & A10
    A3 & A4 & A5 & A6 & A7 --> A9
    A5 & A6 --> B1
    A1 --> B2
    A8 & A9 & B1 & B2 --> B3
    B3 --> B4 & B5
    B4 --> M4["M4 small applications"]
    B4 -.->|later| C1
    C1 --> C2 --> C3 --> C4
    A10 --> C3
```

- **In sequence:** A1, then A2. Everything uses their types and tooling.
- **At the same time:** A3 to A7 touch separate files. B2 can start right after A1. A8, A10 and B1 can overlap.
- **Later:** C1 to C4, in order.
- M4 to M6 get issues once their milestone is approved.
