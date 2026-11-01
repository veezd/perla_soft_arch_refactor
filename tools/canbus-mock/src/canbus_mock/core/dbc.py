"""DBC loading and the single source of signal range/validation rules."""

from __future__ import annotations

import math
from collections.abc import Mapping
from dataclasses import dataclass, field
from pathlib import Path
from types import MappingProxyType
from typing import Any

import cantools
import cantools.database

REPO_DBC = Path("can-db") / "CAN_DB.dbc"


class DbcError(Exception):
    """The DBC file could not be read or parsed."""


class ValidationError(ValueError):
    """A signal value is not representable; the message is shown to the user."""


@dataclass(frozen=True, slots=True)
class SignalSpec:
    name: str
    unit: str
    scale: float
    offset: float
    length: int
    is_signed: bool
    allowed_min: float
    allowed_max: float
    choices: Mapping[int, str]
    initial: float | None

    @property
    def resolution(self) -> float:
        return abs(self.scale)

    def quantize(self, value: float) -> float:
        raw = round((value - self.offset) / self.scale)
        return round(raw * self.scale + self.offset, 9)

    def validate(self, value: float | str) -> float:
        """Parse, range-check and quantise; raise ValidationError with a readable reason."""
        try:
            number = float(value)
        except (TypeError, ValueError):
            raise ValidationError(f"{value!r} is not a number") from None
        if not math.isfinite(number):
            raise ValidationError(f"{value!r} is not a finite number")
        eps = self.resolution / 2
        if number < self.allowed_min - eps or number > self.allowed_max + eps:
            raise ValidationError(
                f"{_fmt(number)} is outside {_fmt(self.allowed_min)} … {_fmt(self.allowed_max)}"
            )
        return self._snap_inside(self.quantize(number))

    def default(self) -> float:
        if self.initial is not None:
            try:
                return self.validate(self.initial)
            except ValidationError:
                pass
        return self._snap_inside(self.quantize(min(max(0.0, self.allowed_min), self.allowed_max)))

    def _snap_inside(self, q: float) -> float:
        if q > self.allowed_max:
            q = round(q - self.resolution, 9)
        elif q < self.allowed_min:
            q = round(q + self.resolution, 9)
        return q


@dataclass(frozen=True, slots=True)
class FrameSpec:
    name: str
    frame_id: int
    is_extended: bool
    length: int
    cycle_time_ms: int | None
    senders: tuple[str, ...]
    signals: tuple[SignalSpec, ...]
    _message: Any = field(compare=False, repr=False, default=None)

    def signal(self, name: str) -> SignalSpec:
        for s in self.signals:
            if s.name == name:
                return s
        raise KeyError(name)

    def default_values(self) -> dict[str, float]:
        return {s.name: s.default() for s in self.signals}

    def encode(self, values: Mapping[str, float]) -> bytes:
        missing = [s.name for s in self.signals if s.name not in values]
        if missing:
            raise ValidationError(f"{self.name}: missing signals {', '.join(missing)}")
        try:
            return bytes(self._message.encode(dict(values), scaling=True, strict=True))
        except (cantools.database.EncodeError, ValueError, KeyError) as e:
            raise ValidationError(f"{self.name}: {e}") from None


class Dbc:
    def __init__(self, path: Path, frames: tuple[FrameSpec, ...]) -> None:
        self.path = path
        self.frames = frames
        self._by_name = {f.name: f for f in frames}

    def frame(self, name: str) -> FrameSpec:
        return self._by_name[name]

    @classmethod
    def load(cls, path: Path) -> Dbc:
        try:
            db = cantools.database.load_file(str(path))
        except (OSError, cantools.database.UnsupportedDatabaseFormatError, ValueError) as e:
            raise DbcError(f"cannot load {path}: {e}") from None
        return cls(Path(path), tuple(_frame_spec(m) for m in db.messages))


def find_repo_dbc(start: Path) -> Path | None:
    start = Path(start).resolve()
    for directory in (start, *start.parents):
        candidate = directory / REPO_DBC
        if candidate.is_file():
            return candidate
    return None


def _frame_spec(msg: Any) -> FrameSpec:
    return FrameSpec(
        name=msg.name,
        frame_id=msg.frame_id,
        is_extended=bool(msg.is_extended_frame),
        length=msg.length,
        cycle_time_ms=msg.cycle_time or None,
        senders=tuple(msg.senders),
        signals=tuple(_signal_spec(s) for s in msg.signals),
        _message=msg,
    )


def _signal_spec(sig: Any) -> SignalSpec:
    if sig.is_signed:
        raw_lo, raw_hi = -(2 ** (sig.length - 1)), 2 ** (sig.length - 1) - 1
    else:
        raw_lo, raw_hi = 0, 2**sig.length - 1
    lo, hi = sorted((raw_lo * sig.scale + sig.offset, raw_hi * sig.scale + sig.offset))
    if sig.minimum is not None and sig.maximum is not None:
        lo, hi = max(lo, sig.minimum), min(hi, sig.maximum)
    choices = {int(k): str(v) for k, v in (sig.choices or {}).items()}
    return SignalSpec(
        name=sig.name,
        unit=sig.unit or "",
        scale=sig.scale,
        offset=sig.offset,
        length=sig.length,
        is_signed=sig.is_signed,
        allowed_min=lo,
        allowed_max=hi,
        choices=MappingProxyType(choices),
        initial=sig.initial,
    )


def _fmt(x: float) -> str:
    return f"{x:g}"
