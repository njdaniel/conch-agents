# Go vs Python worker benchmark

Disposable prototypes for [#2](https://github.com/njdaniel/conch-agents/issues/2). **Not a starting point for production code.** The findings are in [the report](../../docs/benchmarks/go-vs-python.md).

| Path | What |
|---|---|
| `CONTRACT.md` | What both workers must do, and how it differs from real Conch |
| `mock/` | Deterministic stand-in for Conch and a model. Takes every latency timestamp |
| `worker-go/`, `worker-py/` | The two workers, each in a minimal and a realistic variant |
| `harness/conformance.py` | 16 behaviour checks per variant |
| `harness/bench.py` | The measurements |
| `harness/report.py` | Tables from the raw results |
| `results/` | Raw JSON lines, environment and generated tables |

## Run it

Needs Linux with systemd user sessions and cgroup v2, `uv`, Python 3.12+ and Go (which fetches 1.25.0 itself). The pinned CPU numbers in `harness/bench.py` suit an 8-core, 16-thread machine.

```sh
./build.sh
python3 harness/conformance.py       # about 10 seconds
python3 harness/bench.py sat --quick # one phase, short windows
./run_all.sh                         # everything, about 80 minutes
python3 harness/report.py
```

`bench.py` appends to `results/`, so move the old files away first. To run one worker by hand, build, start `build/mock`, and pass any variant in `build/` a config file. `harness/lib.py` shows the format.
