"""gRPC assertion client: watches vehicle-state `Subscribe` and health-monitor `Watch`
and evaluates predicates (itest.pred) on the messages.

A check is written `kind: pred and pred`, kind being a state kind (speed, odometer, battery,
energy, faults_active, fault_event, vehicle_status, display) or `health` (SystemHealth).
"""

from __future__ import annotations

import queue
import threading
import time
from dataclasses import dataclass
from typing import Any

import grpc

from itest.pred import Predicate, PredicateError, parse_conjunction
from itest.stubs import Stubs

STATE_KINDS = ("speed", "odometer", "battery", "energy", "faults_active", "fault_event", "vehicle_status", "display")
HEALTH = "health"
RECONNECT_DELAY_S = 0.2


@dataclass(frozen=True)
class Check:
    kind: str
    preds: list[Predicate]
    text: str

    def holds(self, msg: Any) -> bool:
        return all(p.holds(msg) for p in self.preds)


def parse_check(text: str) -> Check:
    kind, sep, rest = text.partition(":")
    kind = kind.strip()
    if not sep or kind not in (*STATE_KINDS, HEALTH):
        raise PredicateError(f"check {text!r}: expected '<kind>: <predicates>' with kind one of {', '.join((*STATE_KINDS, HEALTH))}")
    preds = parse_conjunction(rest)
    if not preds:
        raise PredicateError(f"check {text!r} has no predicate")
    return Check(kind, preds, text.strip())


@dataclass(frozen=True)
class Event:
    kind: str
    msg: Any
    wall: float
    mono: float


class Watcher:
    """Background streams into one queue; reconnects (the service under test may restart)."""

    def __init__(self, stubs: Stubs, state_addr: str | None, health_addr: str | None, state_kinds: set[str], want_health: bool):
        self._stubs = stubs
        self._stop = threading.Event()
        self._threads: list[threading.Thread] = []
        self._channels: list[grpc.Channel] = []
        self.events: queue.Queue[Event] = queue.Queue()
        self._first: dict[str, threading.Event] = {}
        if state_kinds:
            if not state_addr:
                raise PredicateError("a state check needs --state-addr")
            self._first["state"] = threading.Event()
            self._spawn("state", state_addr, self._state_stream, sorted(state_kinds))
        if want_health:
            if not health_addr:
                raise PredicateError("a health check needs --health-addr")
            self._first["health"] = threading.Event()
            self._spawn("health", health_addr, self._health_stream, None)

    def _spawn(self, name: str, addr: str, stream_fn: Any, arg: Any) -> None:
        ch = grpc.insecure_channel(addr)
        self._channels.append(ch)
        t = threading.Thread(target=self._run, args=(name, ch, stream_fn, arg), daemon=True, name=f"watch-{name}")
        self._threads.append(t)
        t.start()

    def _run(self, name: str, channel: grpc.Channel, stream_fn: Any, arg: Any) -> None:
        while not self._stop.is_set():
            try:
                for ev in stream_fn(channel, arg):
                    self._put(name, ev)
            except grpc.RpcError:
                pass
            except ValueError:  # channel closed while stopping
                return
            self._stop.wait(RECONNECT_DELAY_S)

    def _put(self, name: str, item: Any) -> None:
        self._first[name].set()
        self.events.put(item)

    def _state_stream(self, channel: grpc.Channel, kinds: list[str]):
        stub = self._stubs.state_grpc.VehicleStateServiceStub(channel)
        req = self._stubs.state_pb2.SubscribeRequest(kinds=[self._stubs.state_pb2.Kind.Value("KIND_" + k.upper()) for k in kinds])
        for upd in stub.Subscribe(req, wait_for_ready=True):
            kind = upd.WhichOneof("value")
            if kind is not None:
                yield Event(kind, getattr(upd, kind), time.time(), time.monotonic())

    def _health_stream(self, channel: grpc.Channel, _arg: None):
        stub = self._stubs.health_grpc.HealthServiceStub(channel)
        for msg in stub.Watch(self._stubs.health_pb2.WatchRequest(), wait_for_ready=True):
            yield Event(HEALTH, msg, time.time(), time.monotonic())

    def wait_first(self, timeout_s: float) -> bool:
        """True when every stream has delivered at least one message."""
        deadline = time.monotonic() + timeout_s
        for ev in self._first.values():
            if not ev.wait(max(0.0, deadline - time.monotonic())):
                return False
        return True

    def stop(self) -> None:
        self._stop.set()
        for ch in self._channels:
            ch.close()


@dataclass
class Outcome:
    ok: bool
    elapsed_s: float
    report: str


def wait_checks(
    watcher: Watcher,
    checks: list[Check],
    deadline_wall: float,
    ordered: bool = False,
    only_after_mono: float | None = None,
) -> Outcome:
    """Waits until the checks hold or the wall-clock deadline passes.

    unordered: every check holds on the latest message of its kind (at the same time).
    ordered:   check i is satisfied by a message that arrives after check i-1 was satisfied.
    only_after_mono: messages that arrived earlier are ignored (state that predates the stimulus).
    """
    start = time.monotonic()
    latest: dict[str, Event] = {}
    next_i = 0
    while True:
        remaining = deadline_wall - time.time()
        if remaining <= 0:
            break
        try:
            ev = watcher.events.get(timeout=min(remaining, 0.25))
        except queue.Empty:
            continue
        if only_after_mono is not None and ev.mono <= only_after_mono:
            continue
        latest[ev.kind] = ev
        if ordered:
            if checks[next_i].kind == ev.kind and checks[next_i].holds(ev.msg):
                next_i += 1
                if next_i == len(checks):
                    return Outcome(True, time.monotonic() - start, "")
        elif all(c.kind in latest and c.holds(latest[c.kind].msg) for c in checks):
            return Outcome(True, time.monotonic() - start, "")
    return Outcome(False, time.monotonic() - start, _failure_report(checks, latest, ordered, next_i))


def _failure_report(checks: list[Check], latest: dict[str, Event], ordered: bool, next_i: int) -> str:
    lines = []
    if ordered:
        lines.append(f"ordered checks: {next_i} of {len(checks)} satisfied, waiting for: {checks[min(next_i, len(checks) - 1)].text}")
    for c in checks:
        ev = latest.get(c.kind)
        if ev is None:
            lines.append(f"  [{c.kind}] no message received")
            continue
        for p in c.preds:
            try:
                mark = "ok  " if p.holds(ev.msg) else "FAIL"
                lines.append(f"  [{c.kind}] {mark} {p.describe(ev.msg)}")
            except PredicateError as e:
                lines.append(f"  [{c.kind}] ERROR {e}")
    return "\n".join(lines)


def collect_kinds(checks: list[Check], also: list[str]) -> tuple[set[str], bool]:
    state = {c.kind for c in checks if c.kind != HEALTH} | set(also)
    return state, any(c.kind == HEALTH for c in checks)
