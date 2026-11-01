"""The user-facing event log: capped, thread-safe, with per-level totals and a drain cursor for the GUI."""

from __future__ import annotations

import threading
import time
from collections import deque
from collections.abc import Callable, Hashable
from dataclasses import dataclass
from enum import StrEnum

MAX_ENTRIES = 5000


class Level(StrEnum):
    INFO = "INFO"
    WARN = "WARN"
    ERROR = "ERROR"


@dataclass(frozen=True, slots=True)
class LogEntry:
    t: float  # wall clock, seconds since the epoch
    level: Level
    source: str
    message: str


class LogBook:
    def __init__(self, maxlen: int = MAX_ENTRIES, clock: Callable[[], float] = time.time) -> None:
        self._lock = threading.Lock()
        self._entries: deque[LogEntry] = deque(maxlen=maxlen)
        self._pending: list[LogEntry] = []
        self._counts = dict.fromkeys(Level, 0)
        self._once: set[Hashable] = set()
        self._clock = clock

    def add(self, level: Level, source: str, message: str) -> None:
        entry = LogEntry(self._clock(), level, source, message)
        with self._lock:
            self._entries.append(entry)
            if len(self._pending) < self._entries.maxlen:
                self._pending.append(entry)
            self._counts[level] += 1

    def info(self, source: str, message: str) -> None:
        self.add(Level.INFO, source, message)

    def warn(self, source: str, message: str) -> None:
        self.add(Level.WARN, source, message)

    def error(self, source: str, message: str) -> None:
        self.add(Level.ERROR, source, message)

    def once(self, key: Hashable, level: Level, source: str, message: str) -> bool:
        """Log only the first time `key` is seen (until forgotten). Returns whether it logged."""
        with self._lock:
            if key in self._once:
                return False
            self._once.add(key)
        self.add(level, source, message)
        return True

    def forget(self, predicate: Callable[[Hashable], bool]) -> None:
        with self._lock:
            self._once = {k for k in self._once if not predicate(k)}

    def drain(self) -> list[LogEntry]:
        with self._lock:
            pending, self._pending = self._pending, []
        return pending

    def entries(self) -> list[LogEntry]:
        with self._lock:
            return list(self._entries)

    def counts(self) -> dict[Level, int]:
        with self._lock:
            return dict(self._counts)

    def clear(self) -> None:
        with self._lock:
            self._entries.clear()
            self._pending.clear()
            self._counts = dict.fromkeys(Level, 0)
