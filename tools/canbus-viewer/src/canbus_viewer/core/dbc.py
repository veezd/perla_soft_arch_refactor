"""Plain-text DBC reader: ID, name and sender of each BO_ line, nothing else.

The viewer never decodes (can-bridge does), so cantools is not needed, and it must not be
installed anyway: it pulls in python-can, whose `can` package shadows the generated `can.v1`.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from pathlib import Path

REPO_DBC = Path("can-db") / "CAN_DB.dbc"
EXTENDED_FLAG = 0x80000000
ID_MASK = 0x1FFFFFFF
NO_SENDER = "Vector__XXX"
NO_SENDER_GROUP = "(no sender)"

_BO = re.compile(r"BO_\s+(\d+)\s+(\w+)\s*:\s*\d+\s+(\w+)")


class DbcError(Exception):
    pass


@dataclass(frozen=True)
class DbcFrame:
    frame_id: int
    name: str
    sender: str
    extended: bool

    @property
    def group(self) -> str:
        return NO_SENDER_GROUP if self.sender == NO_SENDER else self.sender


@dataclass(frozen=True)
class Dbc:
    path: Path
    frames: tuple[DbcFrame, ...]
    skipped: tuple[tuple[int, str], ...] = ()  # (line number, line) of BO_ lines that did not parse
    by_id: dict[int, DbcFrame] = field(init=False, repr=False, compare=False)

    def __post_init__(self) -> None:
        object.__setattr__(self, "by_id", {f.frame_id: f for f in self.frames})

    @property
    def ids(self) -> tuple[int, ...]:
        return tuple(f.frame_id for f in self.frames)


def parse_dbc(text: str) -> tuple[list[DbcFrame], tuple[tuple[int, str], ...]]:
    frames, skipped = [], []
    for number, line in enumerate(text.splitlines(), start=1):
        stripped = line.strip()
        if not stripped.startswith("BO_ "):
            continue
        m = _BO.match(stripped)
        if not m:
            skipped.append((number, stripped))
            continue
        raw_id = int(m.group(1))
        frames.append(DbcFrame(raw_id & ID_MASK, m.group(2), m.group(3), bool(raw_id & EXTENDED_FLAG)))
    return frames, tuple(skipped)


def load_dbc(path: Path) -> Dbc:
    path = Path(path)
    try:
        text = path.read_text(encoding="utf-8", errors="replace")
    except OSError as e:
        raise DbcError(f"cannot read {path}: {e.strerror or e}") from e
    frames, skipped = parse_dbc(text)
    if not frames:
        raise DbcError(f"{path.name}: no BO_ frame definitions found")
    return Dbc(path, tuple(frames), skipped)


def find_repo_dbc(start: Path) -> Path | None:
    start = Path(start).resolve()
    for directory in (start, *start.parents):
        candidate = directory / REPO_DBC
        if candidate.is_file():
            return candidate
    return None
