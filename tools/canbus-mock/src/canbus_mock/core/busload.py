"""Worst-case CAN bus load estimate."""

from __future__ import annotations

from collections.abc import Iterable
from typing import Literal

DEFAULT_BITRATE = 500_000
WARN_PERCENT = 70.0
ERROR_PERCENT = 100.0


def frame_bits(dlc: int, extended: bool) -> int:
    """Bits on the wire incl. worst-case stuffing and the 3-bit interframe space."""
    n = 8 * dlc
    if extended:
        return n + 67 + (54 + n - 1) // 4
    return n + 47 + (34 + n - 1) // 4


def load_percent(frames: Iterable[tuple[int, bool, float]], bitrate: int) -> float:
    """frames: (dlc, extended, frames per second)."""
    return sum(frame_bits(dlc, ext) * hz for dlc, ext, hz in frames) / bitrate * 100


def load_level(percent: float) -> Literal["ok", "warn", "error"]:
    if percent > ERROR_PERCENT:
        return "error"
    if percent >= WARN_PERCENT:
        return "warn"
    return "ok"
