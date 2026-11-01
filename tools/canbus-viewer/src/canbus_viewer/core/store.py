"""Per-frame state built from the received stream: latest instance, count, history ring, rate window.

Fed by the GUI's 10 Hz drain. Anomalies in the stream are reported to the LogBook here, where
they are detected, so the GUI only has to render.
"""

from __future__ import annotations

import time
from collections import deque
from collections.abc import Callable, Iterable, Mapping
from dataclasses import dataclass, field

from canbus_viewer.core.formatting import format_id
from canbus_viewer.core.frames import FrameInstance, Source
from canbus_viewer.core.log import Level, LogBook

DEFAULT_DEPTH = 10
MAX_DEPTH = 1000
RATE_WINDOW_NS = 5 * 10**9
SKEW_NS = 10**9
_PER_CONNECTION = ("backwards", "skew")
_PER_DBC = ("unknown", "name")


@dataclass
class FrameState:
    frame_id: int
    latest: FrameInstance
    history: deque[tuple[int, FrameInstance]]  # (sequence number, instance), oldest first
    before_history: tuple[int, FrameInstance] | None = None  # the entry just older than history[0], if any
    count: int = 0
    newest_ts: int = 0
    stamps: deque[int] = field(default_factory=deque)  # bridge timestamps within RATE_WINDOW_NS of newest_ts
    last_by_source: dict[Source, FrameInstance] = field(default_factory=dict)

    @property
    def name(self) -> str:
        return self.latest.name


@dataclass(frozen=True)
class IngestResult:
    new_ids: list[int]
    changed_ids: set[int]
    duplicates: int


class FrameStore:
    def __init__(
        self,
        depth: int = DEFAULT_DEPTH,
        log: LogBook | None = None,
        known: Mapping[int, str] | None = None,
        clock_ns: Callable[[], int] = time.time_ns,
    ) -> None:
        self.depth = depth
        self.log = log or LogBook()
        self._known = dict(known) if known is not None else None
        self._clock_ns = clock_ns
        self._states: dict[int, FrameState] = {}
        self.order: list[int] = []  # first-arrival order

    # ---------------------------------------------------------------- configuration

    def set_known(self, known: Mapping[int, str] | None) -> None:
        """The DBC's id → name map, for the not-in-DBC and name-mismatch warnings."""
        self._known = dict(known) if known is not None else None
        self.log.forget(lambda key: key[0] in _PER_DBC)
        for state in self._states.values():
            self._check_known(state.latest)

    def set_depth(self, depth: int) -> None:
        self.depth = depth
        for state in self._states.values():
            if len(state.history) > depth:
                state.before_history = state.history[-depth - 1]
            state.history = deque(state.history, maxlen=depth)

    def new_connection(self) -> None:
        self.log.forget(lambda key: key[0] in _PER_CONNECTION)

    def clear(self) -> None:
        self._states.clear()
        self.order.clear()

    # ---------------------------------------------------------------- queries

    def get(self, frame_id: int) -> FrameState | None:
        return self._states.get(frame_id)

    def __len__(self) -> int:
        return len(self._states)

    def age_ns(self, frame_id: int) -> int | None:
        state = self._states.get(frame_id)
        if state is None:
            return None
        return max(0, self._clock_ns() - state.latest.timestamp_ns)

    def rate(self, frame_id: int) -> float | None:
        state = self._states.get(frame_id)
        if state is None or len(state.stamps) < 2:
            return None
        if self._clock_ns() - state.newest_ts > RATE_WINDOW_NS:
            return None
        span = max(state.stamps) - min(state.stamps)
        return (len(state.stamps) - 1) * 1e9 / span if span > 0 else None

    # ---------------------------------------------------------------- ingest

    def ingest(self, instances: Iterable[FrameInstance]) -> IngestResult:
        new_ids: list[int] = []
        changed: set[int] = set()
        duplicates = 0
        now = self._clock_ns()
        for inst in instances:
            state = self._states.get(inst.frame_id)
            if state is None:
                state = FrameState(inst.frame_id, inst, deque(maxlen=self.depth))
                self._states[inst.frame_id] = state
                self.order.append(inst.frame_id)
                new_ids.append(inst.frame_id)
                self._check_known(inst)
            else:
                previous = state.last_by_source.get(inst.source)
                if previous == inst:
                    duplicates += 1  # resent by the bridge's snapshot after a reconnect
                    continue
                if previous is not None and inst.timestamp_ns < previous.timestamp_ns:
                    self._warn_backwards(inst, previous)
            if inst.timestamp_ns - now > SKEW_NS:
                self.log.once(
                    ("skew",), Level.WARN, "store",
                    f"can-bridge clock is {(inst.timestamp_ns - now) / 1e9:.1f} s ahead of this machine: AGE is unreliable",
                )
            state.count += 1
            state.latest = inst
            state.last_by_source[inst.source] = inst
            if len(state.history) == state.history.maxlen:
                state.before_history = state.history[0]
            state.history.append((state.count, inst))
            self._add_stamp(state, inst.timestamp_ns)
            changed.add(inst.frame_id)
        return IngestResult(new_ids, changed, duplicates)

    @staticmethod
    def _add_stamp(state: FrameState, ts: int) -> None:
        state.newest_ts = max(state.newest_ts, ts)
        state.stamps.append(ts)
        horizon = state.newest_ts - RATE_WINDOW_NS
        while state.stamps and state.stamps[0] < horizon:
            state.stamps.popleft()

    def _check_known(self, inst: FrameInstance) -> None:
        if self._known is None:
            return
        expected = self._known.get(inst.frame_id)
        if expected is None:
            self.log.once(
                ("unknown", inst.frame_id), Level.WARN, "store",
                f"frame {format_id(inst.frame_id)} ({inst.name}) is not in the DBC; listed under (not in DBC)",
            )
        elif expected != inst.name:
            self.log.once(
                ("name", inst.frame_id), Level.WARN, "store",
                f"frame {format_id(inst.frame_id)} is named {inst.name!r} by can-bridge but {expected!r} in the DBC",
            )

    def _warn_backwards(self, inst: FrameInstance, previous: FrameInstance) -> None:
        self.log.once(
            ("backwards", inst.frame_id), Level.WARN, "store",
            f"frame {format_id(inst.frame_id)} ({inst.name}) {inst.source}: timestamp went backwards by "
            f"{(previous.timestamp_ns - inst.timestamp_ns) / 1e6:.3f} ms",
        )
