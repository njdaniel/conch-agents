"""Shared pieces of the harness: the mock's admin API, worker configs and processes."""

from __future__ import annotations

import http.client
import json
import os
import random
import subprocess
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
BUILD = ROOT / "build"
VARIANTS = ("go-min", "py-min", "go-real", "py-real")
WORDS = (
    "tide harbor lantern bridge market winter forest signal copper garden river window engine "
    "paper stone ladder music shadow orange valley"
).split()


class Mock:
    def __init__(self, port: int = 19080, cpus: str = ""):
        self.port = port
        cmd = [str(BUILD / "mock"), "-listen", f"127.0.0.1:{port}"]
        self.proc = subprocess.Popen((["taskset", "-c", cpus] if cpus else []) + cmd)
        for _ in range(100):
            try:
                self.call("ready")
                return
            except OSError:
                time.sleep(0.05)
        raise RuntimeError("mock did not start")

    def call(self, name: str, **body):
        c = http.client.HTTPConnection("127.0.0.1", self.port, timeout=7200)
        c.request("POST", f"/admin/{name}", json.dumps(body))
        r = c.getresponse()
        data = json.loads(r.read())
        c.close()
        if r.status != 200:
            raise RuntimeError(f"{name}: {data}")
        return data

    def wait_ready(self, n: int, timeout: float = 60) -> float:
        t = time.monotonic()
        while self.call("ready")["ready"] < n:
            if time.monotonic() - t > timeout:
                raise TimeoutError("agents not ready")
            time.sleep(0.002)
        return time.monotonic() - t

    def close(self):
        self.proc.terminate()
        self.proc.wait()


def config(directory: Path, port: int, agents, reminders=None, **over) -> Path:
    """Write a worker config for the given agent indexes."""
    directory.mkdir(parents=True, exist_ok=True)
    out = []
    for i in agents:
        r = random.Random(f"notes-{i}")
        out.append(
            {
                "token": f"tok-{i}",
                "name": f"agent-{i}",
                "channel": f"ch-{i}",
                "channel_id": i + 1,
                "community": "default",
                "system": f"You are agent {i}, a careful helper.",
                "notes": [" ".join(r.choice(WORDS) for _ in range(12)) for _ in range(50)],
                "reminders": reminders(i) if reminders else [],
            }
        )
    cfg = {
        "base_url": f"http://127.0.0.1:{port}",
        "model_url": f"http://127.0.0.1:{port}",
        "state_dir": str(directory),
        "log_path": str(directory / "log"),
        "wait_ms": 25000,
        "queue_limit": 8,
        "context_messages": 20,
        "max_age_ms": 600000,
        "model_timeout_ms": 30000,
        "max_model_calls": 256,
        "retry_max": 2,
        "reply_max_chars": 4000,
        "drain_ms": 10000,
        "agents": out,
    } | over
    p = directory / "config.json"
    p.write_text(json.dumps(cfg))
    os.chmod(p, 0o600)
    return p


def log_events(directory: Path) -> list[dict]:
    p = directory / "log"
    return [json.loads(x) for x in p.read_text().splitlines()] if p.exists() else []
