# Scheduler and recurrence prototype

Disposable code behind the **[M]** figures in [autonomy.md §6](../../../docs/design/autonomy.md#6-resource-use). Not a starting point for the library. It has its own `go.mod`, so it stays outside the module.

| File | What |
|---|---|
| `recur.go` | The daylight saving rule, a 20-year daily simulation, and its speed |
| `main.go` | 10,000 tasks in SQLite, idle checks for due tasks, then 2,000 firings of three synced transactions each |
| `tzsize/` | The same tiny program with and without embedded time zone data |
| `results.txt` | Raw output of the run below |

## Run it

Linux only. It takes a few minutes at most, usually under one. Use a real disk: on tmpfs, syncing costs nothing.

```sh
GOMAXPROCS=2 taskset -c 0,1 go run . -dir .
go build -o with ./tzsize/with && go build -o without ./tzsize/without && ls -l with without
```

## Conditions of the recorded run

- 2026-12-22, AMD Ryzen 7 7700X, two pinned logical CPUs, ext4, Go 1.25.12, `modernc.org/sqlite` 1.53.0, WAL with `synchronous=FULL`.
- **The machine was busy:** load average about 15 on 16 threads. Disk times are probably pessimistic.
- One recorded run. An earlier run of the same method gave 9.1 ms p50 and 24.9 ms p99 per firing, against 12.0 and 26.2 here.
- Not measured: a 4-vCPU server, `conchd` beside it, a real model, or the full schema in the design.
