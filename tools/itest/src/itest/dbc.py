"""Plain-text DBC reader and frame encoder for the few frames the integration test feeds.

cantools is not used: it pulls in python-can, whose `can` package shadows the generated
`can.v1` stubs. Only little-endian, non-multiplexed signals are supported, which covers every
frame the test sends; anything else is an error, never a silently wrong frame.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from pathlib import Path

EXTENDED_FLAG = 0x80000000
ID_MASK = 0x1FFFFFFF

_BO = re.compile(r"^BO_\s+(\d+)\s+(\w+)\s*:\s*(\d+)\s+\w+")
_SG = re.compile(
    r"^SG_\s+(\w+)\s*(\w*)\s*:\s*(\d+)\|(\d+)@([01])([+-])\s*\(\s*([^,\s]+)\s*,\s*([^)\s]+)\s*\)"
)


class DbcError(Exception):
    pass


@dataclass(frozen=True)
class Signal:
    name: str
    start: int
    length: int
    signed: bool
    scale: float
    offset: float

    def to_raw(self, physical: float) -> int:
        raw = round((physical - self.offset) / self.scale)
        lo, hi = (-(1 << (self.length - 1)), (1 << (self.length - 1)) - 1) if self.signed else (0, (1 << self.length) - 1)
        if not lo <= raw <= hi:
            raise DbcError(f"signal {self.name}: value {physical} gives raw {raw}, outside {lo}..{hi}")
        return raw


@dataclass
class Message:
    can_id: int  # without the extended flag
    extended: bool
    name: str
    dlc: int
    signals: dict[str, Signal] = field(default_factory=dict)


class Dbc:
    def __init__(self, messages: list[Message]) -> None:
        self.by_name = {m.name: m for m in messages}

    @classmethod
    def load(cls, path: Path) -> "Dbc":
        try:
            return cls.parse(Path(path).read_text(encoding="utf-8", errors="replace"))
        except OSError as e:
            raise DbcError(f"cannot read DBC {path}: {e.strerror or e}") from None

    @classmethod
    def parse(cls, text: str) -> "Dbc":
        messages: list[Message] = []
        current: Message | None = None
        for line in text.splitlines():
            stripped = line.strip()
            if stripped.startswith("BO_ "):
                m = _BO.match(stripped)
                current = None
                if m:
                    raw_id = int(m.group(1))
                    current = Message(raw_id & ID_MASK, bool(raw_id & EXTENDED_FLAG), m.group(2), int(m.group(3)))
                    messages.append(current)
            elif stripped.startswith("SG_ ") and current is not None:
                m = _SG.match(stripped)
                if not m:
                    continue
                name, mux, start, length, order, sign, scale, offset = m.groups()
                if mux or order != "1":
                    # Not needed by the test; mark as unsupported instead of guessing a layout.
                    current.signals[name] = Signal(name, -1, 0, False, 1.0, 0.0)
                    continue
                current.signals[name] = Signal(name, int(start), int(length), sign == "-", float(scale), float(offset))
        return cls(messages)

    def message(self, name: str) -> Message:
        try:
            return self.by_name[name]
        except KeyError:
            raise DbcError(f"frame {name!r} is not in the DBC") from None

    def encode(self, name: str, values: dict[str, float]) -> tuple[int, bool, bytes]:
        """Returns (can_id, extended, data). Signals not in `values` stay 0."""
        msg = self.message(name)
        word = 0
        for sig_name, physical in values.items():
            sig = msg.signals.get(sig_name)
            if sig is None:
                raise DbcError(f"frame {name} has no signal {sig_name!r}")
            if sig.start < 0:
                raise DbcError(f"signal {name}.{sig_name} is big-endian or multiplexed, not supported")
            raw = sig.to_raw(physical) & ((1 << sig.length) - 1)
            if sig.start + sig.length > msg.dlc * 8:
                raise DbcError(f"signal {name}.{sig_name} does not fit in {msg.dlc} bytes")
            word |= raw << sig.start
        return msg.can_id, msg.extended, word.to_bytes(msg.dlc, "little")

    def raw_frame(self, name: str, data: bytes) -> tuple[int, bool, bytes]:
        msg = self.message(name)
        if len(data) > 8:
            raise DbcError(f"raw data for {name} is longer than 8 bytes")
        return msg.can_id, msg.extended, data
