"""Per-signal value sources for GENERATOR mode. Immutable: live edits swap whole objects."""

from __future__ import annotations

import math
import random
from dataclasses import dataclass

from canbus_mock.core.dbc import SignalSpec, ValidationError


@dataclass(frozen=True, slots=True)
class Constant:
    value: float


@dataclass(frozen=True, slots=True)
class Random:
    lo: float
    hi: float


ValueSource = Constant | Random


def make_constant(spec: SignalSpec, value: float | str) -> Constant:
    return Constant(spec.validate(value))


def make_random(spec: SignalSpec, lo: float | str, hi: float | str) -> Random:
    lo_v, hi_v = spec.validate(lo), spec.validate(hi)
    if lo_v > hi_v:
        raise ValidationError(f"min {lo_v:g} is greater than max {hi_v:g}")
    if spec.choices and not _named_in(spec, lo_v, hi_v):
        raise ValidationError(f"no named value of {spec.name} lies in {lo_v:g} … {hi_v:g}")
    return Random(lo_v, hi_v)


def default_source(spec: SignalSpec) -> Constant:
    return Constant(spec.default())


def draw(source: ValueSource, spec: SignalSpec, rng: random.Random) -> float:
    if isinstance(source, Constant):
        return source.value
    if spec.choices:
        return rng.choice(_named_in(spec, source.lo, source.hi))
    a = (source.lo - spec.offset) / spec.scale
    b = (source.hi - spec.offset) / spec.scale
    a, b = min(a, b), max(a, b)
    raw = rng.randint(math.ceil(a - 1e-9), math.floor(b + 1e-9))
    return round(raw * spec.scale + spec.offset, 9)


def _named_in(spec: SignalSpec, lo: float, hi: float) -> list[float]:
    physical = (round(k * spec.scale + spec.offset, 9) for k in spec.choices)
    return sorted(v for v in physical if lo <= v <= hi)
