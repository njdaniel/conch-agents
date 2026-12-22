# Memory design benchmarks

Disposable programs behind the **[M]** figures in [memory.md](../../../docs/design/memory.md). They are not library code, and this folder has its own `go.mod` to stay outside the library.

| Program | Question | Command, from this folder | Time |
|---|---|---|---|
| `retrieval` | How fast are FTS5 and a plain vector scan? | `GOMAXPROCS=2 taskset -c 0,1 go run ./retrieval` | 64 s |
| `deletion` | Does deleted text survive in the file? | `go run ./deletion` | 2 s |
| `longmemeval` | How often does FTS5 find the needed session? | `go run ./longmemeval path/to/longmemeval_s_cleaned.json` | 55 s |

Raw output is in `results/`. Each program ran once, on 2026-12-22.

**Hardware:** Ryzen 7 7700X, NVMe with ext4, Linux, Go 1.27.5, `modernc.org/sqlite` v1.61.1 (SQLite 3.54.1, sqlite-vec v0.1.9), limited to two cores. Other programs were using the machine: load average was 15–19 during `retrieval`, about 12 during `longmemeval`. Expect run-to-run changes of up to a factor of two or three, most of all in anything that waits for the disk.

**Method**

- `retrieval`: made-up words with a skewed (Zipf) distribution, 245 bytes per record, random 40-bit record ids, ten homes. 200 FTS5 queries of up to eight words joined by OR, returning the text of the best 20. WAL, full sync and secure deletion are on. Vectors are random numbers, so only their speed means anything. The two memory-size lines are for the whole process, and exclude the raw vectors at the end.
- `deletion`: writes a marker word and a marker vector, deletes them, then searches the raw bytes of the database and its log, with SQLite's defaults and with both secure-delete settings.
- `longmemeval`: LongMemEval-S cleaned, 470 answerable questions. Only the user's messages are indexed, per session or per message ("round"), and common words are dropped from the question. `any@5` means at least one needed session is in the first five, and `all@5` means all are. `pooled=true` searches every question's sessions together.

**Dataset**, not included: [xiaowu0162/longmemeval-cleaned](https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned) (MIT), revision `98d7416c24c778c2fee6e6f3006e7a073259d48f`, SHA-256 `d6f21ea9d60a0d56f34a05b609c79c88a451d2ae03597821ea3d5a9678c3a442`.

**Not measured:** a four-vCPU server, embedding speed, answer quality, or anything that calls a model.
