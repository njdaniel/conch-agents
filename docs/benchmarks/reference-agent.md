# The reference agent's cost

What the library itself takes, measured with the [reference agent](../REFERENCE_AGENT.md) as its own process, a real Conch on the same computer, and a scripted model that answers at once. With a real model, nearly all of the waiting is for the model.

To repeat it:

```sh
make conch
CONCH_SRC=$PWD/.conch CONCH_LIVE=1 CONCH_MEASURE=1 go test -count=1 -v -run TestLive/cost ./examples/reference
```

Five runs on 2026-12-23, on an AMD Ryzen 7 7700X with Linux and Go 1.27.5, against Conch `90e9dde`. **Other work kept this computer busy the whole time**, with a load of roughly 10 to 20 on 16 threads, so the times are higher and vary more than on a quiet one.

| What | Lowest and highest of the runs |
|---|---|
| From posting a question to seeing the answer, median of 20 | 37 to 78 ms |
| The slowest of those 20 | 52 to 241 ms |
| Processor time for each answer, polls meanwhile included | 8 to 13 ms |
| Processor use while idle, polling with pauses of 10 ms | 7 to 8% of one thread |
| Memory while idle | 17 to 20 MiB |
| Most memory used | 20 to 21 MiB |
| Size of the program | 17.7 MB |

- **The default pause between polls is 2 seconds, not 10 ms.** A question then waits up to 2 seconds longer, one on average, and the idle processor use is far lower. It was not measured, because it is too small to read reliably in a short run.
- The time to an answer includes Conch's own work, the test's posting and polling, and up to 10 ms of waiting for the next poll.
- Each run is 20 answers, which is all that the agent's limits allow in a minute. That is too few for a reliable p99.
