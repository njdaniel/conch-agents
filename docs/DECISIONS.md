# Decisions

**OD** decisions belong to the owner. **All were accepted on 2026-12-22**, as recommended below. Changing one needs the owner again. **ED** decisions are routine engineering choices, open to challenge in review.

## Owner decisions

| # | Question | Accepted answer |
|---|---|---|
| OD-1 | Language | Go. Conch RPG is rewritten in Go later |
| OD-2 | Library, runtime or service | An in-process library |
| OD-3 | License | MIT |
| OD-4 | Boundary with `conch-bots` | Separate purposes, shared test vectors, no ADR-023 amendment now |
| OD-5 | Use ordinary (unprofiled) agents for now | Yes, in dedicated channels, with local models by default |
| OD-6 | Hosted models | Off unless the operator opts in per destination and tells the channel |
| OD-7 | Concurrency style | Settled by Go: blocking calls that take a `context.Context` |
| OD-8 | Runtime dependencies for M1–M3 | The standard library, plus `modernc.org/sqlite` for state |
| OD-9 | Ask Conch to design a path for agents with memory, member checks or proactive posts | Yes, as a Conch issue under Conch's process |
| OD-10 | File the M1 and M2 issues | Yes. Filing them doesn't start the work: the owner starts Milestone 1 separately |
| OD-11 | Distribution and repository settings | Tagged Git releases until 1.0; protect the default branch; enable private vulnerability reporting |
| OD-12 | Which thread replies count as invoking an agent | Only threads whose first message invoked it; the wider rule is an explicit option, which RPG uses |
| OD-13 | Direction for memory, voice, personality, autonomy and multi-agent (#5 to #9) | [The designs](design/README.md) and their [shared rules](design/CONTRACTS.md). Each step still needs the owner's go-ahead |
| OD-14 | Personality files | JSON, separate from Conch's bot profile |
| OD-15 | First application in Milestone 4 | Conch Personal: reminders, then memory |

### OD-1 Language: Go

**Accepted by the owner on 2026-12-22**, with Conch RPG to be rewritten in Go later.

**Why Go**

- It ships as a single file, with no Python to install.
- The compiler catches many mistakes before the code runs.
- Conch is written in Go, so the server and its agents share one main language and toolchain.
- It uses about 11 times less memory per separate worker and has about 5 times more spare capacity ([benchmark](benchmarks/go-vs-python.md)). Both languages were comfortable at the expected scale, so this wasn't decisive.

**What it costs**

- Conch RPG is about 4,200 lines of working Python and can't import a Go library. Until it is rewritten, RPG and this library each have their own version of the worker logic.
- The library has no existing application to prove it. The reference agent (M2) and one small application (M4) do that instead.
- RPG's shareable code becomes a reference to port, not code to move. Its tests and edge cases still carry over.

The benchmark report recommended Python, only because RPG could have used the library immediately. The owner accepted that cost. Rust and a protocol-only approach were rejected: Rust offers no advantage that matters here, and Conch's API already is the language-neutral protocol.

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

- RPG is MIT, so its behaviour, tests and code can be ported here freely.
- MIT code can be used in Conch (AGPL-3.0). The reverse isn't true, so no Conch code or fixture is copied here.
- **Alternative: Apache-2.0.** It adds an explicit patent grant and is also usable in AGPL-3.0 projects. Choose it if outside contributors or commercial adopters are the priority.
- AGPL would discourage independent agents and wouldn't suit RPG.
- **Go makes one mistake easier:** importing Conch's `pkg/schema` would compile and work, but would bring in AGPL terms. The library defines its own types, and CI rejects any import from the Conch module. Conch's copyright holders could choose to relicense that one package, which would remove the duplication. That is a decision for Conch.

The license is in [LICENSE](../LICENSE). This is engineering advice, not legal advice.

### OD-4 Boundary with `conch-bots`

`conch-bots` runs configured chatbots. This library is for agents with their own code. ADR-023 stands as written. The shared part is a set of conformance vectors: mentions, the default trigger rule, the history bound, sanitizing and error kinds. Conch can use them if it chooses; nothing in Conch has to change. Because both are now Go, `conch-bots` could one day import this library. ADR-023 rules out new dependencies today (N16), so that would need a Conch decision.

### OD-5 Ordinary agents for now

The profiled-bot contract wasn't built when this was decided (its server side merged on 2026-12-22), and it doesn't fit RPG, Personal or Projects ([ARCHITECTURE §2.3](ARCHITECTURE.md#23-limits-of-the-planned-profiled-bots)). The cost is that an agent can read everything in its channels, and Conch doesn't mark it as an LLM. This extends RPG's [OD-1](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/docs/DECISIONS.md) to every application here. RPG's own decision is recorded in its repository, not by this one.

### OD-6 Hosted models

See [SECURITY §6](SECURITY.md#6-hosted-models-and-consent). A stricter option is to allow local models only until Conch can enforce consent. It is safer, but would remove a choice RPG operators have today.

### OD-7 Concurrency

Go settles this. Calls block, take a `context.Context`, and stop when it is cancelled. The runner uses one goroutine per channel.

### OD-8 Dependencies

HTTP, JSON, logging and testing come from the standard library. State needs one dependency: `modernc.org/sqlite` (BSD-3-Clause), the SQLite driver Conch uses. It needs no C compiler, which keeps cross-compiling simple.

The alternative is a plain append-only file, with no dependencies. The benchmark's `go-min` worked that way, but it would need its own compaction and recovery code.

Not now:

- **`modelcontextprotocol/go-sdk`**, which Conch uses, when approvals need it.
- **A WebSocket package**, when a socket transport is built.
- **AI frameworks and vendor SDKs.** The provider calls needed are a few small HTTP requests.

### OD-9 A Conch path for richer agents

Suggested content for the Conch issue: let an agent disclose that it keeps memory; let it check who can read a channel without broad access; and give proactive posts a consented, rate-limited path. This library works without it, but its agents stay unmarked and broadly readable until then. RPG's roadmap phase 3 depends on it.

### OD-10 Filing issues

[ROADMAP.md](ROADMAP.md#issue-hierarchy) lists them. M1 and M2 are filed under [#1](https://github.com/njdaniel/conch-agents/issues/1). Later milestones get issues when the owner approves them.

### OD-11 Distribution and settings

Go modules are published by tagging this repository, so there is no package registry to set up. Applications pin a version in `go.mod`, and `go.sum` checks its contents. Changes to `master` go through a pull request, and force pushes and deletion are blocked. CI becomes a required check once A1 adds it.

### OD-12 Thread follow-ups

ADR-023 lets a bot answer a thread reply only if the thread's **first message** invoked it. It declined the wider rule as a default because one mention partway through would send every later message in that thread to the model ([design §5, N7](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/server-chatbots.md)). RPG uses the wider rule today: once it has replied in a thread, every later human message there invokes it.

Using ADR-023's rule by default keeps the two projects aligned. RPG can keep its behaviour after the rewrite by turning the wider rule on. Asking RPG to change is the alternative, but it would alter how the game feels.

## Engineering decisions

| # | Decision | Why |
|---|---|---|
| ED-1 | Conch's `pkg/schema` is the only wire definition. The library parses the subset it needs and tolerates unknown fields | Avoids a competing contract |
| ED-2 | Read Conch's fixtures in CI from a pinned checkout | Tests against the real thing without copying AGPL files |
| ED-3 | Policy code does no I/O | Easy to test, usable without the runner |
| ED-4 | Claim before acting; never retry a post | A lost reply is better than a duplicate |
| ED-5 | Key state by channel id, not name | A renamed or recreated channel must not inherit state |
| ED-6 | Plain structs and explicit parsing, no validation library | Fewer dependencies |
| ED-7 | `gofmt`, `go vet`, `staticcheck`, `govulncheck` and `go test -race` | Standard Go tooling |
| ED-8 | REST polling first | Restart-safe, works today, already proven in RPG |
| ED-9 | No shared memory interface until two stores exist | One example isn't enough to design from |
| ED-10 | Link-local and metadata addresses are refused explicitly | Go's `IsPrivate` is true for the IPv6 metadata address |
| ED-11 | Applications call the library; there is no plugin discovery | Nothing loads code the operator didn't choose |
| ED-12 | One event at a time per channel; channels run concurrently | Votes and approvals depend on order |
