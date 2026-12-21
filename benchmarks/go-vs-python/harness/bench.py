"""Run measurements and append one JSON object per cell to results/<phase>.jsonl.

Usage: bench.py PHASE [--reps N] [--quick]
Phases: start idle sat rate ingest edge procs soak
Timed cells run one at a time. Idle and soak cells run side by side on separate cores, because
they measure memory, growth and idle CPU rather than speed.
"""

from __future__ import annotations

import argparse
import json
import os
import random
import shutil
import signal
import subprocess
import tempfile
import threading
import time
from pathlib import Path

from lib import BUILD, ROOT, VARIANTS, Mock, config

WORKER_CPUS = {1: "2", 2: "2,3"}
MOCK_CPUS = "4-7,12-15"
HZ = os.sysconf("SC_CLK_TCK")
MODEL = {"ttft_ms": 200, "chunks": 20, "gap_ms": 10}  # about 400 ms per answer
write_lock = threading.Lock()


def proc_cpu(pid: int) -> float:
    f = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()
    return (int(f[11]) + int(f[12])) / HZ


class Worker:
    """One or more worker processes in a transient cgroup with a memory limit and pinned CPUs."""

    def __init__(self, variant: str, configs: list[Path], cpus: str, mem: str = "4G"):
        script = 'b=$1; shift; for c in "$@"; do "$b" "$c" & done; wait'
        cmd = ["systemd-run", "--user", "--scope", "-q", "-p", f"MemoryMax={mem}"]
        cmd += ["-p", "MemorySwapMax=0", "taskset", "-c", cpus]
        cmd += ["sh", "-c", script, "sh", str(BUILD / variant), *map(str, configs)]
        self.n = len(configs)
        self.t0 = time.monotonic()
        self.p = subprocess.Popen(cmd)
        self.cg: Path | None = None

    def attach(self) -> None:
        rel = Path(f"/proc/{self.p.pid}/cgroup").read_text().strip().split("::", 1)[1]
        assert rel.endswith(".scope") and "run-" in rel, rel
        self.cg = Path("/sys/fs/cgroup" + rel)

    def pids(self) -> list[int]:
        out = [int(x) for x in (self.cg / "cgroup.procs").read_text().split()]
        return [p for p in out if p != self.p.pid]

    def cpu(self) -> float:
        return int((self.cg / "cpu.stat").read_text().split()[1]) / 1e6

    def mem(self) -> dict[str, float]:
        """MiB. PSS shares common pages fairly between processes."""
        rss = pss = 0
        for pid in self.pids():
            for line in Path(f"/proc/{pid}/smaps_rollup").read_text().splitlines():
                if line.startswith("Rss:"):
                    rss += int(line.split()[1])
                elif line.startswith("Pss:"):
                    pss += int(line.split()[1])
        cur = int((self.cg / "memory.current").read_text())
        peak = int((self.cg / "memory.peak").read_text())
        return {
            "rss": round(rss / 1024, 2),
            "pss": round(pss / 1024, 2),
            "cgroup": round(cur / 2**20, 2),
            "cgroup_peak": round(peak / 2**20, 2),
        }

    def switches(self) -> int:
        n = 0
        for pid in self.pids():
            for t in Path(f"/proc/{pid}/task").iterdir():
                try:
                    for line in (t / "status").read_text().splitlines():
                        if line.startswith("voluntary_ctxt"):
                            n += int(line.split()[1])
                except OSError:
                    pass
        return n

    def oom(self) -> int:
        ev = dict(x.split() for x in (self.cg / "memory.events").read_text().splitlines())
        return int(ev["oom_kill"])

    def stop(self) -> None:
        if self.p.poll() is None:
            for pid in self.pids():
                try:
                    os.kill(pid, signal.SIGTERM)
                except ProcessLookupError:
                    pass
            try:
                self.p.wait(20)
            except subprocess.TimeoutExpired:
                for pid in self.pids():
                    os.kill(pid, signal.SIGKILL)
                self.p.wait(10)


def cell(phase: str, variant: str, rep: int, c: dict, port=19080, cpus=None, mock_cpus=MOCK_CPUS):
    """Run one cell. c: agents, procs, cores, setup, warm, load, idle_s, settle_s."""
    agents, procs = c["agents"], c.get("procs", 1)
    d = Path(tempfile.mkdtemp(prefix="bench-"))
    mock = Mock(port, mock_cpus)
    row = {"phase": phase, "variant": variant, "rep": rep, "agents": agents, "procs": procs}
    row |= {"cores": c.get("cores", 2), "name": c.get("name", ""), "load": c.get("load")}
    row |= {"setup": c.get("setup", {}), "loadavg": os.getloadavg()[0], "at": time.time()}
    w = None
    try:
        mock.call("setup", **({"agents": agents, "seed": 1000 + rep, "chunks": 20} | c.get("setup", {})))
        per = agents // procs
        cfgs = [
            config(d / str(k), port, range(k * per, (k + 1) * per)) for k in range(procs)
        ]
        w = Worker(variant, cfgs, cpus or WORKER_CPUS[c.get("cores", 2)])
        mock.wait_ready(agents, 120)
        row["ready_s"] = round(time.monotonic() - w.t0, 4)
        w.attach()
        row["start_cpu_s"] = w.cpu()
        time.sleep(c.get("settle_s", 0.5))
        row["mem_ready"] = w.mem()
        if s := c.get("idle_s"):
            a, b, t = w.cpu(), w.switches(), time.monotonic()
            time.sleep(s)
            dt = time.monotonic() - t
            row["idle_cpu_ms_per_s"] = round((w.cpu() - a) * 1000 / dt, 3)
            row["idle_wakeups_per_s"] = round((w.switches() - b) / dt, 2)
            row["mem_idle"] = w.mem()
        if load := c.get("load"):
            if warm := c.get("warm"):
                mock.call("load", **(load | {"duration_ms": warm, "mark": False, "seed": 7}))
                time.sleep(c.get("drain_s", 0.6))
            samples: list[dict] = []
            done = threading.Event()

            def sample():
                every = c.get("sample_s", 1)
                while not done.wait(every):
                    m = w.mem()
                    samples.append({"t": round(time.monotonic() - t, 1), "cpu": w.cpu(), **m})

            a, ma, t = w.cpu(), proc_cpu(mock.proc.pid), time.monotonic()
            th = threading.Thread(target=sample)
            th.start()
            mock.call("load", **(load | {"mark": True, "seed": 100 + rep}))
            busy = time.monotonic() - t
            row["worker_cores_used"] = round((w.cpu() - a) / busy, 3)
            row["mock_cores_used"] = round((proc_cpu(mock.proc.pid) - ma) / busy, 3)
            # Let outstanding answers finish before reading results.
            last, still = -1, 0
            while still < 3:
                time.sleep(0.25)
                r = mock.call("results")
                still = still + 1 if r["replied"] == last else 0
                last = r["replied"]
            done.set()
            th.join()
            row["cpu_s"] = round(w.cpu() - a, 4)
            row["results"] = r
            row["mem_loaded"] = max(samples, key=lambda x: x["pss"], default=None)
            if c.get("keep_samples"):
                row["samples"] = samples
            time.sleep(c.get("after_s", 0))
            row["mem_after"] = w.mem()
            outcomes: dict[str, int] = {}
            for k in range(procs):
                for line in open(d / str(k) / "log"):
                    o = json.loads(line)["outcome"]
                    outcomes[o] = outcomes.get(o, 0) + 1
            row["outcomes"] = outcomes  # warm-up included
        row["oom"] = w.oom()
        row["alive"] = len(w.pids())
    except Exception as e:
        row["error"] = f"{type(e).__name__}: {e}"
    finally:
        if w:
            w.stop()
        mock.close()
        shutil.rmtree(d)
    with write_lock, open(ROOT / "results" / f"{phase}.jsonl", "a") as f:
        f.write(json.dumps(row) + "\n")
    r = row.get("results", {})
    print(
        phase, variant, row["name"], f"a={agents} p={procs} c={row['cores']} rep={rep}",
        f"ready={row.get('ready_s')}", f"pss={(row.get('mem_loaded') or row.get('mem_ready') or {}).get('pss')}",
        f"rps={r['replied'] / r['span_s']:.0f} p50={r['overhead_ms']['p50']:.2f} p99={r['overhead_ms']['p99']:.2f}"
        f" dup={r['duplicates']} mock={row['mock_cores_used']} used={row['worker_cores_used']}" if r else "",
        row.get("error", ""), flush=True,
    )
    return row


def serial(phase: str, cells: list[dict], reps: int) -> None:
    """Every variant runs every cell once per repetition, in a new random order each time."""
    rng = random.Random(phase)
    for rep in range(reps):
        order = [(v, c) for v in VARIANTS for c in cells]
        rng.shuffle(order)
        for v, c in order:
            cell(phase, v, rep, c)


def together(phase: str, jobs: list[tuple[str, dict, str]], rep: int) -> None:
    ts = [
        threading.Thread(
            target=cell, args=(phase, v, rep, c), kwargs={"port": 19100 + i, "cpus": cpus}
        )
        for i, (v, c, cpus) in enumerate(jobs)
    ]
    for t in ts:
        t.start()
    for t in ts:
        t.join()


def closed(ms: int, **kw) -> dict:
    return {"kind": "closed", "outstanding": 64, "passive": 4, "duration_ms": ms} | kw


def opened(rate: float, ms: int, **kw) -> dict:
    return {"kind": "open", "rate": rate, "passive": 4, "duration_ms": ms} | kw


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("phase")
    ap.add_argument("--reps", type=int)
    ap.add_argument("--quick", action="store_true", help="shorter windows, one repetition")
    a = ap.parse_args()
    q = a.quick
    ms = 2000 if q else 5000
    reps = 1 if q else (a.reps or 5)
    (ROOT / "results").mkdir(exist_ok=True)
    if a.phase == "start":
        serial("start", [{"agents": n} for n in (1, 10, 100, 1000)], reps)
    elif a.phase == "idle":  # one full 25 s long-poll cycle
        cpus = ["2", "3", "10", "11"]
        for rep in range(1 if q else (a.reps or 3)):
            jobs = [(v, {"agents": n, "idle_s": 3 if q else 26, "settle_s": 2}) for n in (1, 10, 100, 1000) for v in VARIANTS]
            together("idle", [(v, c, cpus[i % 4]) for i, (v, c) in enumerate(jobs)], rep)
    elif a.phase == "sat":
        cells = [{"agents": n, "cores": k} for n, k in ((100, 1), (1, 2), (10, 2), (100, 2), (1000, 2))]
        serial("sat", [c | {"load": closed(ms), "warm": 1500} for c in cells], reps)
    elif a.phase == "rate":
        cells = [{"name": f"{r}/s", "agents": 100, "load": opened(r, ms * 2)} for r in (5, 50, 200)]
        serial("rate", [c | {"setup": MODEL, "warm": 1500} for c in cells], reps)
    elif a.phase == "ingest":  # mostly messages the agent only reads
        serial("ingest", [{"agents": 100, "cores": 1, "load": closed(ms, passive=50), "warm": 1500}], reps)
    elif a.phase == "edge":
        cells = [
            {"name": "burst", "agents": 100, "load": {"kind": "burst", "per_agent": 20, "passive": 1}},
            {"name": "cancel", "agents": 100, "setup": MODEL, "load": opened(50, ms * 2, cancel_pct=20)},
            {"name": "replay", "agents": 100, "setup": MODEL | {"dup_pct": 20, "drop_pct": 5}, "load": opened(50, ms * 2)},
        ]
        serial("edge", [c | {"warm": 0 if c["name"] == "burst" else 1500} for c in cells], 1 if q else (a.reps or 3))
    elif a.phase == "procs":  # one process per agent inside a simulated 2-vCPU, 4-GiB host
        cells = [{"agents": n, "procs": n, "setup": MODEL, "load": opened(10, ms * 2), "warm": 1500, "settle_s": 1} for n in (1, 10, 100)]
        serial("procs", cells, 1 if q else (a.reps or 3))
    elif a.phase == "soak":
        c = {"agents": 100, "cores": 1, "setup": MODEL, "warm": 5000, "sample_s": 10, "keep_samples": True, "after_s": 1 if q else 30}
        c["load"] = opened(10, 5000 if q else 1800_000)
        together("soak", [(v, c, x) for v, x in zip(VARIANTS, ("2", "3", "10", "11"))], 0)
    else:
        ap.error("unknown phase")


if __name__ == "__main__":
    main()
