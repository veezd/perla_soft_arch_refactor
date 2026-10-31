"""GENERATOR mode: frame plans and the periodic / sequential / random schedules."""

from __future__ import annotations

import heapq
import math
import random
from collections.abc import Iterator, Mapping
from dataclasses import dataclass
from types import MappingProxyType
from typing import Literal

from canbus_mock.core.dbc import FrameSpec, ValidationError
from canbus_mock.core.frames import OutFrame, Schedule, Scheduled, build_frame
from canbus_mock.core.values import ValueSource, default_source, draw

DEFAULT_PERIOD_S = 1.0
Mode = Literal["periodic", "sequential", "random"]


@dataclass(frozen=True, slots=True)
class FramePlan:
    spec: FrameSpec
    sources: Mapping[str, ValueSource]
    period_s: float

    def with_source(self, name: str, source: ValueSource) -> FramePlan:
        self.spec.signal(name)
        return FramePlan(self.spec, MappingProxyType(dict(self.sources) | {name: source}), self.period_s)

    def with_period(self, period_s: float) -> FramePlan:
        if not (period_s > 0 and math.isfinite(period_s)):
            raise ValidationError(f"period must be a positive number, got {period_s!r}")
        return FramePlan(self.spec, self.sources, float(period_s))

    @property
    def faster_than_dbc(self) -> bool:
        cycle = self.spec.cycle_time_ms
        return cycle is not None and self.period_s < cycle / 1000 - 1e-9


def default_plan(spec: FrameSpec) -> FramePlan:
    sources = {s.name: default_source(s) for s in spec.signals}
    period = spec.cycle_time_ms / 1000 if spec.cycle_time_ms else DEFAULT_PERIOD_S
    return FramePlan(spec, MappingProxyType(sources), period)


def render(plan: FramePlan, rng: random.Random) -> OutFrame:
    values = {s.name: draw(plan.sources[s.name], s, rng) for s in plan.spec.signals}
    return build_frame(plan.spec, values)


@dataclass(frozen=True)
class GeneratorConfig:
    mode: Mode = "periodic"
    order: tuple[str, ...] = ()
    gap_s: float = 0.01
    repeat: bool = True
    count: int = 100


class LivePlans:
    """Frame plans shared with the engine thread; `set` is a single atomic dict assignment."""

    def __init__(self, plans: Mapping[str, FramePlan] | None = None) -> None:
        self._plans: dict[str, FramePlan] = dict(plans or {})

    def __getitem__(self, name: str) -> FramePlan:
        return self._plans[name]

    def __contains__(self, name: object) -> bool:
        return name in self._plans

    def set(self, name: str, plan: FramePlan) -> None:
        self._plans[name] = plan

    def items(self) -> Iterator[tuple[str, FramePlan]]:
        return iter(list(self._plans.items()))


def make_schedule(config: GeneratorConfig, plans: LivePlans, rng: random.Random) -> Schedule:
    if not config.order:
        raise ValueError("select at least one frame")
    if config.mode == "periodic":
        return PeriodicSchedule(plans, config.order, rng)
    if config.mode == "sequential":
        return SequentialSchedule(plans, config.order, config.gap_s, config.repeat, rng)
    return RandomSchedule(plans, config.order, config.gap_s, config.repeat, config.count, rng)


class _RenderingSchedule:
    """Caches the rendered frame between peek() and advance()."""

    def __init__(self, plans: LivePlans, rng: random.Random) -> None:
        self._plans = plans
        self._rng = rng
        self._pending: Scheduled | None = None

    def _next(self) -> tuple[float, str] | None:
        raise NotImplementedError

    def _consume(self) -> None:
        raise NotImplementedError

    def peek(self) -> Scheduled | None:
        if self._pending is None:
            nxt = self._next()
            if nxt is None:
                return None
            at, name = nxt
            self._pending = Scheduled(at, render(self._plans[name], self._rng))
        return self._pending

    def advance(self) -> None:
        if self.peek() is not None:
            self._pending = None
            self._consume()


class PeriodicSchedule(_RenderingSchedule):
    """Each frame on its own period; a period change re-times that frame's next send."""

    def __init__(self, plans: LivePlans, order: tuple[str, ...], rng: random.Random) -> None:
        super().__init__(plans, rng)
        self._seq = 0
        # (at, seq, name, last_at, period used to compute at; None for the first send)
        self._heap: list[tuple[float, int, str, float, float | None]] = []
        for name in order:
            self._push(0.0, name, 0.0, None)

    def _push(self, at: float, name: str, last_at: float, period: float | None) -> None:
        heapq.heappush(self._heap, (at, self._seq, name, last_at, period))
        self._seq += 1

    def _next(self) -> tuple[float, str]:
        while True:
            at, _, name, last_at, period = self._heap[0]
            current = self._plans[name].period_s
            if period is None or period == current:
                return at, name
            heapq.heappop(self._heap)
            self._push(last_at + current, name, last_at, current)

    def _consume(self) -> None:
        at, _, name, _, _ = heapq.heappop(self._heap)
        period = self._plans[name].period_s
        self._push(at + period, name, at, period)


class SequentialSchedule(_RenderingSchedule):
    def __init__(self, plans: LivePlans, order: tuple[str, ...], gap_s: float, repeat: bool, rng: random.Random) -> None:
        super().__init__(plans, rng)
        self._order, self._gap, self._repeat, self._n = order, gap_s, repeat, 0

    def _next(self) -> tuple[float, str] | None:
        if not self._repeat and self._n >= len(self._order):
            return None
        return self._n * self._gap, self._order[self._n % len(self._order)]

    def _consume(self) -> None:
        self._n += 1


class RandomSchedule(_RenderingSchedule):
    def __init__(
        self, plans: LivePlans, order: tuple[str, ...], gap_s: float, repeat: bool, count: int, rng: random.Random
    ) -> None:
        super().__init__(plans, rng)
        self._order, self._gap, self._repeat, self._count, self._n = order, gap_s, repeat, count, 0

    def _next(self) -> tuple[float, str] | None:
        if not self._repeat and self._n >= self._count:
            return None
        return self._n * self._gap, self._rng.choice(self._order)

    def _consume(self) -> None:
        self._n += 1
