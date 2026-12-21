"""Print Markdown tables from results/*.jsonl: median [min-max] over repetitions."""

from __future__ import annotations

import json
from statistics import median

from lib import ROOT, VARIANTS


def rows(phase: str) -> list[dict]:
    p = ROOT / "results" / f"{phase}.jsonl"
    return [json.loads(x) for x in p.read_text().splitlines()] if p.exists() else []


def fmt(x: float) -> str:
    return f"{x:,.0f}" if abs(x) >= 100 else f"{x:.1f}" if abs(x) >= 10 else f"{x:.2f}"


def table(title: str, data: list[dict], label, value) -> None:
    keys = list(dict.fromkeys(label(r) for r in sorted(data, key=lambda r: (r["cores"], r["agents"], (r.get("load") or {}).get("rate", 0)))))
    print(f"\n**{title}**\n\n| | {' | '.join(VARIANTS)} |\n|---|{'---:|' * len(VARIANTS)}")
    for k in keys:
        out = []
        for v in VARIANTS:
            xs = []
            for r in data:
                if r["variant"] == v and label(r) == k and "error" not in r:
                    x = value(r)
                    if x is not None:
                        xs.append(x)
            out.append(f"{fmt(median(xs))} [{fmt(min(xs))}–{fmt(max(xs))}]" if xs else "–")
        print(f"| {k} | {' | '.join(out)} |")


def events(r: dict) -> float:
    return r["results"]["sent"] * (1 + r["load"]["passive"])


def main() -> None:
    def agents(r):
        return f"{r['agents']:,} agents"

    d = rows("start")
    table("Start to ready, ms", d, agents, lambda r: r["ready_s"] * 1000)
    table("CPU used to start, ms", d, agents, lambda r: r["start_cpu_s"] * 1000)
    d = rows("idle")
    table("Idle memory (PSS), MiB", d, agents, lambda r: r["mem_idle"]["pss"])
    table("Idle memory (RSS), MiB", d, agents, lambda r: r["mem_idle"]["rss"])
    table("Idle CPU, ms per second", d, agents, lambda r: r["idle_cpu_ms_per_s"])
    table("Idle wakeups per second", d, agents, lambda r: r["idle_wakeups_per_s"])
    for v in VARIANTS:
        m = {n: median([r["mem_idle"]["pss"] for r in d if r["variant"] == v and r["agents"] == n] or [0]) for n in (1, 1000)}
        print(f"- {v}: {(m[1000] - m[1]) / 999 * 1024:.0f} KiB per extra idle agent")

    def cores(r):
        return f"{r['agents']:,} agents, {r['cores']} core{'s' if r['cores'] > 1 else ''}"

    for phase in ("sat", "ingest"):
        d = rows(phase)
        table(f"{phase}: answers per second", d, cores, lambda r: r["results"]["replied"] / r["results"]["span_s"])
        table(f"{phase}: CPU-seconds per 1,000 messages", d, cores, lambda r: r["cpu_s"] / events(r) * 1000)
        table(f"{phase}: p99 worker overhead, ms", d, cores, lambda r: r["results"]["overhead_ms"]["p99"])
        table(f"{phase}: peak PSS, MiB", d, cores, lambda r: (r["mem_loaded"] or {}).get("pss"))
        table(f"{phase}: mock cores used", d, cores, lambda r: r["mock_cores_used"])

    def name(r):
        return r["name"]

    d = rows("rate")
    for q in ("p50", "p95", "p99"):
        table(f"rate: {q} worker overhead (model time excluded), ms", d, name, lambda r: r["results"]["overhead_ms"][q])
    table("rate: p50 total answer time, ms", d, name, lambda r: r["results"]["latency_ms"]["p50"])
    table("rate: worker cores used", d, name, lambda r: r["worker_cores_used"])
    table("rate: CPU-seconds per 1,000 messages", d, name, lambda r: r["cpu_s"] / events(r) * 1000)
    d = rows("edge")
    table("edge: answered, % of triggers", d, name, lambda r: 100 * r["results"]["replied"] / r["results"]["sent"])
    table("edge: dropped by queue limit", d, name, lambda r: r["outcomes"].get("dropped", 0))
    table("edge: p99 worker overhead, ms", d, name, lambda r: r["results"]["overhead_ms"]["p99"])
    c = [r for r in d if r["name"] == "cancel"]
    table("edge: p95 cancel to closed model connection, ms", c, name, lambda r: r["results"]["cancel_ms"]["p95"])

    def procs(r):
        return f"{r['procs']} processes"

    d = rows("procs")
    table("procs: total PSS after load, MiB", d, procs, lambda r: r["mem_after"]["pss"])
    table("procs: cgroup peak, MiB", d, procs, lambda r: r["mem_after"]["cgroup_peak"])
    table("procs: PSS per process, MiB", d, procs, lambda r: r["mem_after"]["pss"] / r["procs"])
    table("procs: start all, s", d, procs, lambda r: r["ready_s"])
    table("procs: p99 worker overhead, ms", d, procs, lambda r: r["results"]["overhead_ms"]["p99"])
    d = rows("soak")
    if d:
        print("\n**soak**\n\n| | minutes | answers | PSS at 2 min | at end | after 30 s idle | cores | p50 / p99 overhead, ms | duplicates |\n|---|---:|---:|---:|---:|---:|---:|---:|---:|")
        for r in sorted(d, key=lambda r: VARIANTS.index(r["variant"])):
            s, x = r["samples"], r["results"]
            early = min(s, key=lambda y: abs(y["t"] - 120))["pss"]
            print(f"| {r['variant']} | {x['span_s'] / 60:.0f} | {x['replied']:,} of {x['sent']:,} | {early} | {s[-1]['pss']} | {r['mem_after']['pss']} | {r['worker_cores_used']} | {x['overhead_ms']['p50']:.2f} / {x['overhead_ms']['p99']:.2f} | {x['duplicates']} |")
    every = [r for p in ("start", "idle", "sat", "rate", "ingest", "edge", "procs", "soak") for r in rows(p)]
    bad = [
        r
        for r in every
        if "error" in r
        or r.get("oom")
        or r.get("results", {}).get("duplicates")
        or r.get("results", {}).get("violations")
    ]
    print(f"\nCells: {len(every)}. Cells with errors, OOM kills, duplicate posts or violations: {len(bad)}.")
    for r in bad:
        print("-", r["phase"], r["variant"], r["name"], r["agents"], r.get("error"), r.get("results", {}).get("violations"))
    if every:
        l = sorted(r["loadavg"] for r in every)
        print(f"Host load average at cell start: median {l[len(l) // 2]:.1f}, range {l[0]:.1f}–{l[-1]:.1f}.")


if __name__ == "__main__":
    main()
