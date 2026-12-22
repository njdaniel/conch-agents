"""Append-only journal; every write reaches the OS before returning."""

from __future__ import annotations

import os


class State:
    def __init__(self, directory: str):
        path = os.path.join(directory, "journal")
        self._claims: set[str] = set()
        self.cursors: dict[int, int] = {}
        if os.path.exists(path):
            with open(path) as f:
                for line in f:
                    p = line.split()
                    if len(p) < 3:
                        continue
                    if p[0] == "c":
                        self._claims.add(f"{p[1]} {p[2]}")
                    elif p[0] == "p":
                        self.cursors[int(p[1])] = int(p[2])
        self._fd = os.open(path, os.O_CREAT | os.O_WRONLY | os.O_APPEND, 0o600)

    def claim(self, agent: int, key: str) -> bool:
        k = f"{agent} {key}"
        if k in self._claims:
            return False
        os.write(self._fd, f"c {k}\n".encode())
        self._claims.add(k)
        return True

    def finish(self, agent: int, key: str, outcome: str) -> None:
        os.write(self._fd, f"f {agent} {key} {outcome}\n".encode())

    def set_cursor(self, agent: int, event_id: int) -> None:
        os.write(self._fd, f"p {agent} {event_id}\n".encode())

    def close(self) -> None:
        os.close(self._fd)
