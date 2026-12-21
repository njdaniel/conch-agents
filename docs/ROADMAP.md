# Roadmap

**Status: proposed.** Only Milestone 0 is authorized. Each later milestone starts when the owner approves it.

| Milestone | Result | Depends on |
|---|---|---|
| 0 | Architecture, threat model, Go vs Python benchmark, decisions | – |
| 1 | A library that works offline and with a local model | Benchmark reviewed; OD-1 to OD-8, OD-10, OD-12 |
| 2 | A reference agent on a real, disposable Conch | M1 |
| 3 | RPG using the shared parts | M2 release for C2 onwards; C1 can start earlier |
| 4 | Small Projects and Personal applications | M2; owner approval of each |
| 5 | Shared memory, scheduling, tools and proactive posts | Working versions from M4 |
| 6 | Multi-agent, voice, hosting study | M5 and Conch decisions |

## Milestone 0: Decisions

- **Deliverables:** this documentation (drafted), and the matched Go vs Python benchmark in [#2](https://github.com/njdaniel/conch-agents/issues/2) ([runtime results](benchmarks/go-vs-python.md) done; coding-agent productivity comparison **not run**).
- **Accept when:** the benchmark is published and reviewed, the owner has answered OD-1 to OD-12, and the decisions are recorded as accepted or changed.
- **Security gate:** independent review of the threat model.
- **Tests:** every cited file exists at its pinned commit; diagrams render; both benchmark prototypes pass the same conformance checks before they are measured.

## Milestone 1: Library

- **Deliverables:** package, core rules, state, providers, fake transport, runner, conformance vectors.
- **Accept when:**
  - an example agent runs with no network, Conch or model;
  - the same agent runs against a local Ollama;
  - every framework control in [SECURITY.md](SECURITY.md) that applies to M1 has a test.
- **Security gate:** review of triggers, claims, prompt envelope and provider HTTP.
- **Tests:** injection, scope isolation, guest bound, loops, crash at each step, cancellation, limits, redaction, hostile provider responses.

## Milestone 2: Reference agent on Conch

- **Deliverables:** REST transport, disposable `conchd` harness, reference agent, optional presence and cancel, setup guide, first tagged release.
- **Accept when**, against a real `conchd`:
  - an explicit mention gets exactly one thread reply, including across a restart;
  - unrelated channels are refused, and whispers are not answered;
  - a revoked credential stops the agent;
  - Conch works normally with the agent stopped.
- **Security gate:** full review before the release.
- **Tests:** positive and negative end-to-end runs with a minimal manifest; fixture tests at the pinned commit; a measurement of library overhead and memory use.

## Milestone 3: RPG migration

Work happens in conch-rpg under its own rules. Each step is one revertible pull request.

- **Deliverables:** RPG on a pinned release, with duplicated modules removed.
- **Accept when:** all RPG modes behave as before; its existing tests pass without weakened assertions; no database migration; rollback has been exercised.
- **Security gate:** RPG owner sign-off for the new dependency; review of the DM/player secrecy tests.
- **Tests:** `make check`, the golden mention table, RPG's `scripts/integration/` run, and new guest-bound tests.

**Reversal point:** if C2 shows that sharing makes RPG more complicated, stop at C1 and reconsider the scope.

## Milestone 4: Two small applications

Each gets its own repository, after approval.

- **Projects:** answers questions about one repository and summarizes CI, with a read-only GitHub credential. It makes no external writes. Simple CI alerts can use Conch webhooks and need no agent.
- **Personal:** one person, one private channel, notes they can view and delete, and reminders. Scheduling is implemented inside the application. It acts as its own agent, never as the person.
- **Accept when:** each is in regular use, and what was duplicated between them and RPG is written down.
- **Security gate:** a threat model for each application. Unprompted posts go only to the channel the person chose.
- **Tests:** private data never reaches another channel; reminders fire once across restarts; the GitHub credential can't write.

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

Drafts. They are filed under #1 after OD-10, using Conch's template: context, files, acceptance criteria, required tests, blocked by. File paths assume Python; if the benchmark changes the language, the split stays and the paths change.

### Milestone 1

| Issue | Files | Done when | Blocked by |
|---|---|---|---|
| **A1** Package, license, tooling, CI | `pyproject.toml`, `uv.lock`, `Makefile`, `LICENSE`, CI workflow | `make check` passes locally and in CI, on Python 3.12 and the newest supported version; actions pinned by commit; CI can check out Conch at a pinned commit for fixture tests | [#2](https://github.com/njdaniel/conch-agents/issues/2), OD-1, 3, 7, 8 |
| **A2** Core types | `core/types.py`, `core/errors.py` | Types from ARCHITECTURE §5; closed error sets; two communities with the same ids never compare equal | A1 |
| **A3** Triggers, mentions, loop guard | `core/triggers.py`, `core/mentions.py`, `vectors/` | RPG's loop cases pass with its wider thread rule turned on; the default follows OD-12; matches Conch's golden mention table | A2, OD-12 |
| **A4** State | `state/base.py`, `state/sqlite.py`, `state/identity.py` | Once-only under crash tests; cursor rules from ARCHITECTURE §4; second process refused; a different server or recreated channel refused; no message text stored | A2 |
| **A5** Provider interface, bounded HTTP, mock | `providers/base.py`, `providers/http.py`, `providers/mock.py`, `secrets.py` | Streaming size limit, total deadline, redaction, per-destination hosted opt-in | A2 |
| **A6** Transport interface and fake | `transports/base.py`, `transports/memory.py` | Fake reproduces Conch's refusals, guests and one-level threads | A2 |
| **A7** Prompt envelope and output sanitizing | `core/prompt.py`, `core/sanitize.py` | Injection and tag-escape tests pass; all three history-bound rules tested | A2 |
| **A8** Ollama and OpenAI-compatible | `providers/ollama.py`, `providers/openai.py` | Offline HTTP tests; optional local Ollama run | A5 |
| **A9** Runner, limits, cancellation | `runner.py`, `core/limits.py`, `state/budget.py` | Crash, ordering, cancel, rate, budget and outage tests; disclosure command answers without a model call; offline example agent | A3–A7 |
| **A10** Anthropic adapter | `providers/anthropic.py` | Matches RPG's behaviour; refused without the hosted opt-in | A5 |

### Milestone 2

| Issue | Files | Done when | Blocked by |
|---|---|---|---|
| **B1** Conch REST transport | `transports/conch_rest.py` | Parses Conch's fixtures; calls only the listed routes; accepts a path prefix | A5, A6 |
| **B2** Disposable `conchd` harness | `tests/live/` | Builds a pinned Conch, provisions a minimal agent, cleans up | A1 |
| **B3** Reference agent and end-to-end tests | `examples/reference/`, setup guide | Every M2 acceptance item is automated | A8, A9, B1, B2 |
| **B4** Security review and release 0.1.0 | Changelog, compatibility table | Findings resolved; tag created with owner approval | B3 |
| **B5** Presence and cancel (optional) | `transports/conch_runs.py` | A cancel in Conch stops the call; works without these grants too | B3 |

### Milestone 3, in conch-rpg

| Issue | Change | Blocked by |
|---|---|---|
| **C1** | Use shared mentions, sanitizing and rate limiter | A3, A7, A9; an owner-approved pinned commit, since no release exists yet; RPG dependency sign-off |
| **C2** | Convert the loop to async and use the shared providers. Existing configuration files, hosted ones included, work unchanged after both upgrade and rollback | C1, A8, A10, B4 |
| **C3** | Use the shared transport and runner, with `State` over RPG's tables, a process lock, the identity check and the history bound | C2 |
| **C4** | Remove duplicated modules; record the rollback procedure | C3, after a period of normal use |

### Order of work

```mermaid
flowchart LR
    BM["#2 benchmark"] --> A1
    A1 --> A2
    A2 --> A3 & A4 & A5 & A6 & A7
    A5 --> A8 & A10
    A3 & A4 & A5 & A6 & A7 --> A9
    A5 & A6 --> B1
    A1 --> B2
    A8 & A9 & B1 & B2 --> B3
    B3 --> B4 & B5
    A3 & A7 & A9 --> C1
    C1 & A8 & A10 & B4 --> C2
    C2 --> C3 --> C4
```

- **In sequence:** the benchmark, then A1, then A2. Everything uses their types and tooling.
- **At the same time:** A3 to A7 touch separate files. B2 can start right after A1. A8, A10 and B1 can overlap.
- **One at a time:** C1 to C4, because they change the same RPG files.
- M4 to M6 get issues once their milestone is approved.
