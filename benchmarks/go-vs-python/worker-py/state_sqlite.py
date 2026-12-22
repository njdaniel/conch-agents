"""SQLite state: WAL, synchronous=NORMAL, one transaction per write."""

from __future__ import annotations

import os
import sqlite3


class State:
    def __init__(self, directory: str):
        self._db = sqlite3.connect(os.path.join(directory, "state.db"), isolation_level=None)
        self._db.execute("PRAGMA journal_mode=WAL")
        self._db.execute("PRAGMA synchronous=NORMAL")
        self._db.executescript(
            """CREATE TABLE IF NOT EXISTS claims (agent INTEGER, key TEXT, outcome TEXT,
                 PRIMARY KEY (agent, key)) WITHOUT ROWID;
               CREATE TABLE IF NOT EXISTS cursors (agent INTEGER PRIMARY KEY, id INTEGER NOT NULL)"""
        )
        self.cursors: dict[int, int] = dict(self._db.execute("SELECT agent, id FROM cursors"))

    def claim(self, agent: int, key: str) -> bool:
        cur = self._db.execute(
            "INSERT OR IGNORE INTO claims (agent, key) VALUES (?, ?)", (agent, key)
        )
        return cur.rowcount == 1

    def finish(self, agent: int, key: str, outcome: str) -> None:
        self._db.execute(
            "UPDATE claims SET outcome = ? WHERE agent = ? AND key = ?", (outcome, agent, key)
        )

    def set_cursor(self, agent: int, event_id: int) -> None:
        self._db.execute(
            "INSERT INTO cursors VALUES (?, ?) ON CONFLICT(agent) DO UPDATE SET id = excluded.id",
            (agent, event_id),
        )

    def close(self) -> None:
        self._db.close()
