# Decisions

**OD** decisions belong to the owner. All are **proposed**; none is approved. **ED** decisions are routine engineering choices, open to challenge in review.

## Owner decisions

| # | Question | Recommendation |
|---|---|---|
| OD-1 | Language | Python 3.12+. The [runtime benchmark](benchmarks/go-vs-python.md) supports it; the coding-agent productivity comparison in [#2](https://github.com/njdaniel/conch-agents/issues/2) hasn't been run |
| OD-2 | Library, runtime or service | An in-process library |
| OD-3 | License | MIT |
| OD-4 | Boundary with `conch-bots` | Separate purposes, shared test vectors, no ADR-023 amendment now |
| OD-5 | Use ordinary (unprofiled) agents for now | Yes, in dedicated channels, with local models by default |
| OD-6 | Hosted models | Off unless the operator opts in per destination and tells the channel |
| OD-7 | Async I/O (if Python) | Yes, which makes RPG's loop async during migration |
| OD-8 | Runtime dependencies for M1–M3 (if Python) | `httpx` only |
| OD-9 | Ask Conch to design a path for agents with memory, member checks or proactive posts | Yes, as a Conch issue under Conch's process |
| OD-10 | File the M1 and M2 issues | Yes, once OD-1 to OD-8 are settled |
| OD-11 | Distribution and repository settings | Tagged Git releases until 1.0; protect the default branch; enable private vulnerability reporting |
| OD-12 | Which thread replies count as invoking an agent | Only threads whose first message invoked it; the wider rule is an explicit option, which RPG uses |

### OD-1 Language: Python

The [runtime benchmark](benchmarks/go-vs-python.md) for [#2](https://github.com/njdaniel/conch-agents/issues/2) is done. Go uses about 11 times less memory per separate worker and has about 5 times more spare capacity. Neither matters at the expected scale: 100 realistic Python workers fit in 2.2 GiB, and Python adds about 3 ms to a 400 ms reply. **Still open:** #2 also asks for a coding-agent productivity comparison, which hasn't been run.

The only application that needs this code today is written in Python. The Go worker that might have shared it isn't built, and ADR-023 places it in Conch's module with no new dependencies (N16). A Go library would start with no users.

| | Python | Go | Protocol or schema only | Rust |
|---|---|---|---|---|
| Current consumer | **RPG** | None that can adopt it | Both, but saves little code | None |
| Reuse now | About 900 lines from RPG, already tested | Policies from `conch-adapter`, AGPL and internal | Test vectors | None |
| Developer speed | High | Good | n/a | Lower |
| CPU and memory | Higher; the wait is for the model | Lower | n/a | Lowest |
| Local models | HTTP to Ollama or vLLM; the richest direct tooling | HTTP | n/a | HTTP |
| Concurrency | `asyncio`; enough for tens of channels | Stronger | n/a | Strong |
| MCP SDK | Official, MIT, 2.4.x, large dependency tree | Official, used by Conch | n/a | Not evaluated |
| Dependency risk | Low with `httpx` alone; high with AI frameworks | Low | None | Moderate |
| Packaging | Needs Python or a container | **Single binary** | n/a | Single binary |
| Platforms | Linux, macOS, Windows | Same | All | Same |
| Shares Conch's types | No; checked by tests | Only by importing AGPL code | Partly | No |
| License fit | MIT works for every consumer | Importing `pkg/schema` brings in AGPL terms | Good | Good |

These are engineering judgements. The CPU, memory and concurrency rows are now measured in the [report](benchmarks/go-vs-python.md).

**What would change the recommendation.** Set before any results exist, so they can't be bent to fit:

- Go, if Python can't run the expected number of separate agent processes on a 2-vCPU, 4-GiB host with headroom. Each application runs as its own process, so memory per process matters more than peak throughput.
- Go, if Python's own overhead is a noticeable share of reply time once the model's delay is included.
- Python, if both handle realistic loads comfortably, because reuse and RPG compatibility then decide it.
- A hybrid only if a specific need justifies the extra process.

**Result:** the third rule applies. The number of processes was never fixed. If you expect hundreds of separate workers on one small host, the first rule points to Go.

**The cost of choosing Python:** two implementations of some rules, here and in `conch-bots`. Shared vectors (OD-4) are how they stay aligned. **Revisit if** a Go application appears that isn't `conch-bots`, or if single-binary installation becomes a requirement.

A protocol-only approach was rejected as the main product because Conch's API already *is* the language-neutral protocol. A second one would compete with `pkg/schema`. Rust offers no advantage that matters here.

### OD-2 Form: library

| | Library | Standalone runtime hosting agents | Network service |
|---|---|---|---|
| Processes to run | The application only | One more | One more, plus an API |
| Credentials | One application's | Every hosted agent's | Every client's |
| If compromised | One application | All of them | All of them |
| Upgrades | Each application pins its own version | All together | All together, plus API versioning |
| Benefit now | Removes duplicate code | None yet | None yet |

"Runtime" here means a loop inside the application's process. Managed hosting is examined in M6, and Conch already plans one worker per trust domain rather than a shared one.

### OD-3 License: MIT

- RPG is MIT, so code can move in either direction with no relicensing step.
- MIT code can be used in Conch (AGPL-3.0). The reverse isn't true, so no Conch code or fixture is copied here.
- **Alternative: Apache-2.0.** It adds an explicit patent grant and is also usable in AGPL-3.0 projects. Choose it if outside contributors or commercial adopters are the priority.
- AGPL would discourage independent agents and wouldn't suit RPG.

Until this is decided, the repository has no license and others can't legally reuse it. This is engineering advice, not legal advice.

### OD-4 Boundary with `conch-bots`

`conch-bots` runs configured chatbots. This library is for agents with their own code. ADR-023 stands as written. The shared part is a set of conformance vectors: mentions, the default trigger rule, the history bound, sanitizing and error kinds. Conch can use them if it chooses; nothing in Conch has to change.

### OD-5 Ordinary agents for now

The profiled-bot contract isn't built, and it wouldn't fit RPG, Personal or Projects ([ARCHITECTURE §2.3](ARCHITECTURE.md#23-limits-of-the-planned-profiled-bots)). The cost is that an agent can read everything in its channels, and Conch doesn't mark it as an LLM. This extends RPG's still-open [OD-1](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/docs/DECISIONS.md) to every application here, so please decide the two together.

### OD-6 Hosted models

See [SECURITY §6](SECURITY.md#6-hosted-models-and-consent). A stricter option is to allow local models only until Conch can enforce consent. It is safer, but would remove a choice RPG operators have today.

### OD-7 Async

Several channels, cancellation, concurrent model calls, and later sockets and schedules all need concurrency. Changing a public API from sync to async afterwards would break every user. RPG's loop is synchronous today, so its move to the shared provider and transport (C2, C3) includes converting that loop. The pure helpers (C1) don't need it.

### OD-8 Dependencies

`httpx` is BSD-3-Clause, at 0.29.0, and RPG already uses it. It brings in `httpcore`, `anyio`, `certifi` and `idna`. It is still pre-1.0, so versions are pinned in the lockfile. Declare `sniffio` (MIT or Apache-2.0) with it: without it, `httpcore` repeats a failed import on every request, which cost about a third of throughput in the [benchmark](benchmarks/go-vs-python.md).

Not now:

- **`mcp` 2.4.0** (MIT) installs a web server stack, `pydantic`, `httpx2`, JWT and telemetry packages. It becomes an optional extra when approvals need it.
- **`websockets` 17.4** (BSD-3-Clause, no dependencies) becomes an optional extra when a socket transport is built.
- **AI frameworks and vendor SDKs.** The provider calls needed are a few small HTTP requests.

### OD-9 A Conch path for richer agents

Suggested content for the Conch issue: let an agent disclose that it keeps memory; let it check who can read a channel without broad access; and give proactive posts a consented, rate-limited path. This library works without it, but its agents stay unmarked and broadly readable until then. RPG's roadmap phase 3 depends on it.

### OD-10 Filing issues

[ROADMAP.md](ROADMAP.md#issue-hierarchy) holds the drafts. Nothing is filed until you approve.

### OD-11 Distribution and settings

RPG can pin a Git tag by commit through `uv`. Publishing to PyPI can wait until the API is stable; the name `conch-agents` was unclaimed on 2026-12-21. The default branch `master` is unprotected.

### OD-12 Thread follow-ups

ADR-023 lets a bot answer a thread reply only if the thread's **first message** invoked it. It declined the wider rule as a default because one mention partway through would send every later message in that thread to the model ([design §5, N7](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/server-chatbots.md)). RPG uses the wider rule today: once it has replied in a thread, every later human message there invokes it.

Using ADR-023's rule by default keeps the two projects aligned. RPG keeps its behaviour by turning the wider rule on. Asking RPG to change is the alternative, but it would alter how the game feels.

## Engineering decisions

| # | Decision | Why |
|---|---|---|
| ED-1 | Conch's `pkg/schema` is the only wire definition. The library parses the subset it needs and tolerates unknown fields | Avoids a competing contract |
| ED-2 | Read Conch's fixtures in CI from a pinned checkout | Tests against the real thing without copying AGPL files |
| ED-3 | Policy code does no I/O | Easy to test, usable without the runner |
| ED-4 | Claim before acting; never retry a post | A lost reply is better than a duplicate |
| ED-5 | Key state by channel id, not name | A renamed or recreated channel must not inherit state |
| ED-6 | Frozen dataclasses and explicit parsing, no validation library | Matches RPG; fewer dependencies |
| ED-7 | `uv`, `ruff`, `mypy --strict`, `pytest`, as in RPG | One toolchain for both |
| ED-8 | REST polling first | Restart-safe, works today, already proven in RPG |
| ED-9 | No shared memory interface until two stores exist | One example isn't enough to design from |
| ED-10 | Link-local and metadata addresses are refused explicitly | Python's `is_private` includes them |
| ED-11 | Applications call the library; there is no plugin discovery | Nothing loads code the operator didn't choose |
| ED-12 | One event at a time per channel; channels run concurrently | Votes and approvals depend on order |
