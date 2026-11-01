"""Replay schedule: a filtered recording on its own timeline, optionally looped."""

from __future__ import annotations

from bisect import bisect_left, bisect_right
from dataclasses import dataclass

from canbus_mock.core.frames import Scheduled
from canbus_mock.core.recording import Instance, Recording

MIN_LOOP_PERIOD_S = 0.001


@dataclass(frozen=True)
class ReplayFilter:
    start_ns: int | None = None  # inclusive
    end_ns: int | None = None  # inclusive
    frames: frozenset[str] | None = None  # None = all frames


class ReplaySchedule:
    def __init__(
        self,
        recording: Recording,
        flt: ReplayFilter = ReplayFilter(),
        cycle: bool = False,
        loop_gap_s: float = 0.0,
    ) -> None:
        instances = recording.instances
        times = [i.t_ns for i in instances]
        lo = 0 if flt.start_ns is None else bisect_left(times, flt.start_ns)
        hi = len(instances) if flt.end_ns is None else bisect_right(times, flt.end_ns)
        self._instances: list[Instance] = [
            i for i in instances[lo:hi] if flt.frames is None or i.frame.name in flt.frames
        ]
        self._cycle = cycle
        if self._instances:
            self._t0 = self._instances[0].t_ns
            span = (self._instances[-1].t_ns - self._t0) / 1e9
            self._loop_period = max(span + loop_gap_s, MIN_LOOP_PERIOD_S)
        self._position = 0
        self._loop = 0
        self._pending: Scheduled | None = None

    @property
    def total(self) -> int:
        return len(self._instances)

    @property
    def position(self) -> int:
        return self._position

    @property
    def loop(self) -> int:
        return self._loop

    def instance(self, index: int) -> Instance:
        return self._instances[index]

    def seek(self, index: int) -> None:
        self._position = min(max(index, 0), self.total)
        self._pending = None

    def peek(self) -> Scheduled | None:
        if self._pending is None and self._position < self.total:
            inst = self._instances[self._position]
            at = (inst.t_ns - self._t0) / 1e9 + self._loop * self._loop_period
            self._pending = Scheduled(at, inst.frame, self._position)
        return self._pending

    def advance(self) -> None:
        if self._position >= self.total:
            return
        self._pending = None
        self._position += 1
        if self._position == self.total and self._cycle:
            self._position = 0
            self._loop += 1
