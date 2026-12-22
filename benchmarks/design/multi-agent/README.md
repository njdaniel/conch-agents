# Cost of delegation without a model

Disposable. It supports [multi-agent.md §6](../../../docs/design/multi-agent.md#6-resource-use) and isn't a starting point for library code.

```sh
go build -o multiagent . && taskset -c 2,3 ./multiagent   # Linux only, under a minute
```

It uses two cores, makes a temporary database in the current folder, and deletes it.

**What it does.** 200 times for each size, it writes a waiting parent and 1 to 8 children in one transaction, moves each child to `running` and `done` in separate transactions, then ends the parent. SQLite runs with WAL and full sync, so each transaction waits for the disk. Each child row holds 4 KiB, which the design wouldn't store. It then blocks 10,000 goroutines on child contexts and cancels them. Memory is PSS.

**Machine.** Ryzen 7 7700X, Linux 7.0, ext4 on NVMe, Go 1.27.5, `modernc.org/sqlite` v1.53.0, 2026-12-22. **Other programs were using the CPU and disk.** The load average was 16 to 19.

## Results

Milliseconds, median / 95th percentile. Runs 1 to 3 used an earlier version with the same database work.

| Run | 1 child | 2 | 4 | 8 |
|---|---:|---:|---:|---:|
| 1 | 2.86 / 8.31 | 1.76 / 7.11 | 3.00 / 5.60 | 5.53 / 9.48 |
| 2 | 1.34 / 1.87 | 1.89 / 2.70 | 3.27 / 6.32 | 6.23 / 9.23 |
| 3 | 1.33 / 2.45 | 1.93 / 3.23 | 3.56 / 7.04 | 66.71 / 82.71 |
| 4 | 15.08 / 20.97 | 22.70 / 32.24 | 38.99 / 49.68 | 72.74 / 94.89 |
| 5 | 16.41 / 22.58 | 2.88 / 27.45 | 4.01 / 6.63 | 7.27 / 10.84 |
| 6 | 1.47 / 2.27 | 2.37 / 26.46 | 41.15 / 51.74 | 68.94 / 82.42 |

The results fall into two groups about ten times apart. The slow group is probably disk flushes waiting behind other programs. I haven't confirmed that.

| Run | Memory per blocked goroutine | Cancel all 10,000 |
|---|---:|---:|
| 4 | 2.68 KiB | 5.1 ms |
| 5 | 2.70 KiB | 4.0 ms |
| 6 | 2.72 KiB | 9.8 ms |
