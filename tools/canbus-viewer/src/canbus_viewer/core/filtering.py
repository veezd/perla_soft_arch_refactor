"""The FILTER box and FRAMES ticks → which frames and which of their signals are visible."""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import dataclass

from canbus_viewer.core.formatting import format_id


@dataclass(frozen=True, slots=True)
class Match:
    signals: tuple[str, ...] | None  # None = all signals
    expand: bool  # matched through signal names only: show the frame expanded


ALL = Match(None, False)


@dataclass(frozen=True)
class FrameFilter:
    text: str = ""
    hidden_ids: frozenset[int] = frozenset()

    @property
    def needle(self) -> str:
        needle = self.text.strip().lower()
        return needle[2:] if needle.startswith("0x") else needle

    @property
    def active(self) -> bool:
        return bool(self.needle)

    def match(self, frame_id: int, name: str, signal_names: Sequence[str]) -> Match | None:
        if frame_id in self.hidden_ids:
            return None
        needle = self.needle
        if not needle or needle in format_id(frame_id).lower() or needle in name.lower():
            return ALL
        hits = tuple(s for s in signal_names if needle in s.lower())
        return Match(hits, True) if hits else None
