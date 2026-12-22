# Go vs Python for agent workers

Runtime results for [#2](https://github.com/njdaniel/conch-agents/issues/2), measured on 2026-12-21. The coding-agent productivity experiment in that issue **has not been run**.

> **Decision, 2026-12-22: the owner chose Go**, accepting that Conch RPG will be rewritten later. The recommendation below is kept as written before that decision. It favoured Python only because RPG could have used the library at once. See [OD-1](../DECISIONS.md#od-1-language-go).

## Recommendation

**Python, on the runtime evidence.** Go is clearly lighter, but the difference doesn't matter at the scale these applications are expected to run at. Reuse and compatibility with Conch RPG then decide it. The final decision was Nick's.

The rules were written into [OD-1](../DECISIONS.md) before any measurement:

| Rule | Result | Points to |
|---|---|---|
| Go, if Python can't run the expected number of separate processes on 2 vCPUs and 4 GiB with headroom | 100 realistic Python workers peaked at 2.2 GiB, and answered normally | Python, up to about 100 processes |
| Go, if Python's own overhead is a noticeable share of reply time | 3.4 ms of a 408 ms reply (0.8%). Real models are usually slower than this mock | Python |
| Python, if both handle realistic loads comfortably | Both answered every request at 5, 50 and 200 answers per second | Python |
| Hybrid, only for a specific need | None found. It would add a process and an IPC boundary to save a few milliseconds | No hybrid |

**No one has set the expected number of processes.** I assumed tens at most, since each application is one process. **Choose Go instead if** you expect hundreds of separately isolated workers on one small host, for example as managed hosting, or if a single-file install matters more than reusing RPG's code.

## What was compared

Both workers implement one [contract](../../benchmarks/go-vs-python/CONTRACT.md): triggers, scope checks, bounded context, note retrieval, streaming model calls, retries, cancellation, durable claims, reminders and restart. All four variants pass the same 16 behaviour checks.

| Variant | HTTP | State | Installed size |
|---|---|---|---:|
| `go-min` | standard library | file | 8.7 MB binary |
| `py-min` | hand-written | file | 105 MB runtime |
| `go-real` | standard library | SQLite | 14.9 MB binary |
| `py-real` | `httpx` | SQLite | 105 MB runtime + 3.7 MB packages |

**Compare `go-real` with `py-real` for a decision.** The minimal pair shows how much is the language and how much is the libraries.

Go 1.25.0 and CPython 3.14.6 with default garbage collection, on a Ryzen 7 7700X with Linux 7.0. Workers were pinned to one or two cores with a 4 GiB cgroup limit. That *simulates* a small server; a real 2-vCPU host has slower cores. The mock ran on other cores and used at most 1.8 of its 8 hardware threads (2.7 in the burst test).

## Results

Medians. Ranges and every other table are in [tables.md](../../benchmarks/go-vs-python/results/tables.md). The run had 384 cells, with no errors, duplicate posts, isolation violations or out-of-memory kills.

### Memory: Go's clearest win

One process per agent, 100 processes, under light load:

```mermaid
xychart-beta
    title "Peak memory of 100 separate workers (MiB)"
    x-axis ["go-min", "go-real", "py-min", "py-real"]
    y-axis "MiB" 0 --> 2400
    bar [168, 212, 1289, 2279]
```

| | go-min | py-min | go-real | py-real | real: Python ÷ Go |
|---|---:|---:|---:|---:|---:|
| Per process, 100 processes, MiB | 1.7 | 12.9 | 2.1 | 22.8 | **11×** |
| Start all 100, s | 0.15 | 4.0 | 0.23 | 5.4 | 23× |
| 100 agents in one process under full load, 2 cores, MiB | 35 | 40 | 34 | 53 | 1.6× |
| 1,000 agents in one process, idle, MiB | 92 | 96 | 100 | 137 | 1.4× |

The gap is the interpreter and its libraries, paid once per process. Each extra agent in a shared process costs about the same in either language (83–115 KiB). Sharing a process between trust domains isn't an option, though, because it would weaken isolation.

**Projection for a 4 GiB host**, keeping 1 GiB for the system: about 135 `py-real` workers, against well over 1,000 `go-real`. The Go figure is extrapolated far beyond the 100 measured. Real applications load more code than this prototype, so expect fewer of both.

### Latency: no practical difference

100 agents, with a mock model that takes about 400 ms. "Overhead" excludes the model's time.

| | go-min | py-min | go-real | py-real |
|---|---:|---:|---:|---:|
| Overhead at 5 answers/s, p50 / p99, ms | 1.2 / 3.6 | 1.3 / 2.5 | 1.3 / 3.7 | 3.4 / 7.6 |
| Overhead at 200 answers/s, p50 / p99, ms | 1.0 / 3.7 | 1.1 / 2.7 | 1.0 / 3.5 | 3.3 / 19.7 |
| Total answer time at 5/s, p50, ms | 406 | 406 | 406 | 408 |
| Cancel to closed connection, p95, ms | 0.3 | 0.4 | 0.4 | 1.9 |

### CPU and throughput: `httpx` is the cost, not Python

```mermaid
xychart-beta
    title "Answers per second at saturation, 100 agents, one core"
    x-axis ["go-min", "go-real", "py-min", "py-real"]
    y-axis "Answers per second" 0 --> 5000
    bar [4203, 3002, 4689, 625]
```

| | go-min | py-min | go-real | py-real |
|---|---:|---:|---:|---:|
| Answers/s, one core | 4,203 | 4,689 | 3,002 | 625 |
| Answers/s, two cores | 6,480 | 4,505 | 4,211 | 676 |
| Cores used at 5 answers/s | 0.01 | 0.01 | 0.01 | 0.04 |
| Cores used at 200 answers/s | 0.14 | 0.17 | 0.16 | 0.64 |

- On one core, minimal Python matched minimal Go. Its JSON parser is written in C, and most of the work is system calls. Go pulls ahead with a second core, which one Python process can't use.
- `py-real` manages about a fifth of `go-real`'s throughput. That is still 625 answers per second, far beyond any expected community.

### Stability

In the 30-minute soak at 10 answers per second, all four variants answered 18,001 of 18,001 messages with no duplicates. Resident memory grew by 2–5 MiB between minutes 2 and 30, at a similar rate in all four. Both languages keep claimed or invoked ids in memory in this prototype, which probably explains it. A production library should bound them.

## Findings that affect the design

1. **Give each agent its own `httpx` client.** httpx rescans its whole connection pool on every request. With one shared client, throughput was about 65 answers per second in a single exploratory run. Separate clients raised it to about 390.
2. **Install `sniffio` with `httpx`.** Without it, httpcore repeats a failed import on every request. Adding it raised that to about 610.
3. **Bound every in-memory set**, including claimed and invoked ids.

## Limits of this evidence

- **The machine was busy.** Other programs kept the load average around 7, and up to 34 during the separate-process cells. Runs were pinned, repeated 3–5 times in random order, and recorded with the load. Timings from the separate-process cells are noisy; memory isn't affected.
- **Tuning wasn't equal.** I profiled and tuned `py-real` three times, and Go not at all. Go could probably do better, so read the CPU figures as favouring Python.
- **Two behaviours differed.** Go's HTTP client silently retries a dropped read, while Python waited the 50 ms the contract asks for. This explains Python's 53–57 ms p99 in the replay test, against about 3 ms for Go. In the burst test, `go-real` dropped far fewer messages (48 against about 1,100), probably because waiting for SQLite slowed its reading. I haven't confirmed that.
- **The one-process, one-agent load test was oversubscribed:** 10 requests per second to an agent that can answer about 2.5. Only its memory figures are useful.
- **Shared pages.** Idle and soak cells ran side by side, so their PSS is slightly low. The separate-process figures above use cgroup peaks instead.
- **One mock, one machine.** No real Conch, model, TLS or network delay.

**Not run**

| What | Why |
|---|---|
| 1,000 separate processes | Python would need about 22 GiB, far over the 4 GiB limit |
| Garbage collection timings | Not collected. Only their effect on latency is visible |
| Reminders under load | Checked for correctness only |
| Free-threaded Python, `uvloop`, other Python versions, macOS, Windows | Out of scope for a first pass |
| A mixed Go and Python design | No result justified building one |
| **Paired coding-agent runs (time, tokens, defects)** | The language was chosen without it. This acceptance criterion in #2 is unmet |

## Decision matrix

| | Go | Python | Evidence |
|---|---|---|---|
| Memory per isolated worker | **11× less** | Fine up to about 100 | Measured |
| Speed at realistic load | Equal | Equal | Measured |
| Spare capacity | **About 5× more** | Enough | Measured |
| Installation | **One file** | Runtime and packages, or a container | Measured size |
| Reuse from RPG | None | **About 900 tested lines** | [Audit](../ARCHITECTURE.md) |
| Existing consumer | None | **Conch RPG** | Audit |
| Same language as Conch | **Yes**, but importing its code brings in AGPL terms | No | Audit |
| AI libraries | Adequate | **Broader** | Judgement |
| Coding-agent time, tokens and defects | Unknown | Unknown | Not run |
