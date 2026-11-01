"""The single send thread: maps a schedule's timeline onto monotonic deadlines."""

from __future__ import annotations

import threading
import time
from collections import deque
from dataclasses import dataclass
from typing import Protocol

from canbus_mock.core.frames import OutFrame, Schedule

LATE_THRESHOLD_S = 0.001


class SendError(Exception):
    """A frame could not be written to the bus."""


class Sink(Protocol):
    def send(self, frame: OutFrame) -> None: ...


class Clock(Protocol):
    def now(self) -> float: ...

    def wait_until(self, deadline: float, cancel: threading.Event) -> bool:
        """Block until `deadline`; False if `cancel` was set first."""
        ...


class MonotonicClock:
    """Sleeps until SPIN_S before the deadline, then busy-waits for sub-millisecond accuracy."""

    SPIN_S = 0.001
    MAX_SLEEP_S = 0.05  # bounds how long a stop request can go unnoticed

    def now(self) -> float:
        return time.perf_counter()

    def wait_until(self, deadline: float, cancel: threading.Event) -> bool:
        while (remaining := deadline - time.perf_counter()) > self.SPIN_S:
            if cancel.wait(min(remaining - self.SPIN_S, self.MAX_SLEEP_S)):
                return False
        while time.perf_counter() < deadline:
            pass
        return not cancel.is_set()


@dataclass(frozen=True, slots=True)
class TxRecord:
    t: float
    frame: OutFrame
    index: int | None
    late_s: float
    error: str | None


@dataclass
class Stats:
    sent: int = 0
    late: int = 0
    errors: int = 0


class SendEngine:
    def __init__(self, clock: Clock | None = None, log_size: int = 20_000) -> None:
        self._clock = clock or MonotonicClock()
        self._records: deque[TxRecord] = deque(maxlen=log_size)
        self._cancel = threading.Event()
        self._thread: threading.Thread | None = None
        self.stats = Stats()
        self.finished = False
        self.error: str | None = None

    @property
    def running(self) -> bool:
        return self._thread is not None and self._thread.is_alive()

    def start(self, schedule: Schedule, sink: Sink, speed: float = 1.0) -> None:
        if self.running:
            raise RuntimeError("engine already running")
        self._cancel = threading.Event()
        self._thread = threading.Thread(
            target=self.run, args=(schedule, sink, speed), name="canbus-mock-send", daemon=True
        )
        self._thread.start()

    def stop(self) -> None:
        self._cancel.set()
        if self._thread is not None:
            self._thread.join()
            self._thread = None

    def drain(self) -> list[TxRecord]:
        out = []
        while self._records:
            out.append(self._records.popleft())
        return out

    def run(self, schedule: Schedule, sink: Sink, speed: float = 1.0) -> None:
        """The send loop, on the calling thread. An unexpected error ends the run and lands in `error`."""
        self.finished = False
        self.error = None
        try:
            self._loop(schedule, sink, speed)
        except Exception as e:  # noqa: BLE001 - reported to the GUI instead of killing the thread silently
            self.error = f"{type(e).__name__}: {e}"

    def _loop(self, schedule: Schedule, sink: Sink, speed: float) -> None:
        """A frame is advanced only after it is sent."""
        clock, cancel, stats = self._clock, self._cancel, self.stats
        anchor_t = clock.now()
        anchor_at: float | None = None
        while not cancel.is_set():
            item = schedule.peek()
            if item is None:
                self.finished = True
                break
            if anchor_at is None:
                anchor_at = item.at
            deadline = anchor_t + (item.at - anchor_at) / speed
            if not clock.wait_until(deadline, cancel):
                break
            now = clock.now()
            late = max(0.0, now - deadline)
            error = None
            try:
                sink.send(item.frame)
            except SendError as e:
                error = str(e)
                stats.errors += 1
            else:
                stats.sent += 1
            if late > LATE_THRESHOLD_S:
                stats.late += 1
            self._records.append(TxRecord(now, item.frame, item.index, late, error))
            schedule.advance()
