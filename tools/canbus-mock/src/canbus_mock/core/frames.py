"""Outgoing frames and the Schedule protocol shared by replay, generator and engine."""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass
from types import MappingProxyType
from typing import Protocol

from canbus_mock.core.dbc import FrameSpec


@dataclass(frozen=True, slots=True)
class OutFrame:
    arbitration_id: int
    is_extended: bool
    data: bytes
    name: str
    values: Mapping[str, float]


def build_frame(spec: FrameSpec, values: Mapping[str, float]) -> OutFrame:
    return OutFrame(
        arbitration_id=spec.frame_id,
        is_extended=spec.is_extended,
        data=spec.encode(values),
        name=spec.name,
        values=MappingProxyType(dict(values)),
    )


@dataclass(frozen=True, slots=True)
class Scheduled:
    at: float  # seconds on the schedule's own timeline
    frame: OutFrame
    index: int | None = None  # replay instance index (filtered)


class Schedule(Protocol):
    def peek(self) -> Scheduled | None:
        """Next frame to send; idempotent until advance(). None = finished."""
        ...

    def advance(self) -> None:
        """Consume the frame returned by peek()."""
        ...
