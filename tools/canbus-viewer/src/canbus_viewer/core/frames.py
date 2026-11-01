"""Immutable value types for frames received from can-bridge. Built on the stream thread, read by the GUI."""

from __future__ import annotations

from dataclasses import dataclass
from enum import StrEnum


class Source(StrEnum):
    RX = "RX"  # FRAME_SOURCE_RECEIVED: sent by another node
    TX = "TX"  # FRAME_SOURCE_TRANSMITTED: sent by the bridge's own device
    UNKNOWN = "?"


@dataclass(frozen=True, slots=True)
class Signal:
    name: str
    value: float
    unit: str = ""
    label: str = ""


@dataclass(frozen=True, slots=True)
class FrameInstance:
    frame_id: int  # extended IDs without the DBC's bit-31 flag, as can-bridge sends them
    name: str
    source: Source
    timestamp_ns: int  # can-bridge receive time, ns since the epoch
    raw: bytes
    signals: tuple[Signal, ...]
