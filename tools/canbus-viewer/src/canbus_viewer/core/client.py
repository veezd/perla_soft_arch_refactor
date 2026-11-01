"""BridgeClient: one thread holding a Subscribe stream to can-bridge, reconnecting with backoff.

Thread → GUI: FrameInstances in `intake` (a deque; append/popleft are atomic), link events in
`_events`, log entries in the LogBook. GUI → thread: start() and stop() only.
"""

from __future__ import annotations

import threading
import time
from collections import deque
from collections.abc import Iterator, Sequence
from dataclasses import dataclass
from enum import StrEnum

import grpc

from canbus_viewer.core.backoff import Backoff
from canbus_viewer.core.frames import FrameInstance, Signal, Source
from canbus_viewer.core.log import LogBook
from canbus_viewer.core.stubs import Stubs

MAX_PENDING = 200_000  # ~50 s of a saturated 500 kbit/s bus; beyond this the GUI has stalled
READY_TIMEOUT_S = 3.0
POLL_S = 0.2  # how quickly blocking waits notice stop()
STABLE_S = 5.0  # a stream open this long without frames still counts as a success for the backoff
_SOURCES = {1: Source.RX, 2: Source.TX}


class LinkState(StrEnum):
    OFFLINE = "OFFLINE"
    CONNECTING = "CONNECTING"
    LIVE = "LIVE"
    RETRYING = "RETRY"


@dataclass(frozen=True)
class LinkEvent:
    state: LinkState
    detail: str = ""
    retry_in: float | None = None
    at: float = 0.0  # time.monotonic() when entered


def _close(channel: grpc.Channel) -> None:
    """Close after grpc's connectivity poller has exited.

    channel_ready_future runs a poller thread that keeps watching for up to 0.2 s after the
    future is done; closing the channel under it raises ValueError in that thread.
    """
    state = getattr(channel, "_connectivity_state", None)
    deadline = time.monotonic() + 0.5
    while state is not None and getattr(state, "polling", False) and time.monotonic() < deadline:
        time.sleep(0.02)
    channel.close()


def instance_from_proto(resp) -> FrameInstance:
    f = resp.frame
    return FrameInstance(
        frame_id=f.id,
        name=f.name,
        source=_SOURCES.get(resp.source, Source.UNKNOWN),
        timestamp_ns=f.timestamp.seconds * 1_000_000_000 + f.timestamp.nanos,
        raw=bytes(f.raw_data),
        signals=tuple(Signal(s.name, s.value, s.unit, s.label) for s in f.signals),
    )


class BridgeClient:
    def __init__(
        self,
        stubs: Stubs,
        log: LogBook,
        backoff: Backoff | None = None,
        max_pending: int = MAX_PENDING,
        ready_timeout: float = READY_TIMEOUT_S,
    ) -> None:
        self.stubs = stubs
        self.log = log
        self.backoff = backoff or Backoff()
        self.max_pending = max_pending
        self.ready_timeout = ready_timeout
        self.intake: deque[FrameInstance] = deque()
        self.state = LinkEvent(LinkState.OFFLINE)
        self._events: deque[LinkEvent] = deque()
        self._dropped = 0
        self._dropped_lock = threading.Lock()
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None
        self._call = None
        self.address = ""

    # ---------------------------------------------------------------- GUI side

    @property
    def running(self) -> bool:
        return self._thread is not None and self._thread.is_alive()

    def start(self, address: str, ids: Sequence[int]) -> None:
        self.stop()
        self.address = address
        self._stop = threading.Event()
        self.backoff.reset()
        self._thread = threading.Thread(
            target=self._run, args=(address, tuple(ids), self._stop), name="bridge-client", daemon=True
        )
        self._thread.start()

    def stop(self) -> None:
        if self._thread is None:
            return
        self._stop.set()
        call = self._call
        if call is not None:
            call.cancel()
        self._thread.join(timeout=5)
        self._thread = None
        self._set_state(LinkEvent(LinkState.OFFLINE))

    def drain(self) -> list[FrameInstance]:
        out = []
        pop = self.intake.popleft
        for _ in range(len(self.intake)):
            out.append(pop())
        return out

    def take_events(self) -> list[LinkEvent]:
        out = []
        while self._events:
            out.append(self._events.popleft())
        return out

    @property
    def dropped(self) -> int:
        return self._dropped

    def take_dropped(self) -> int:
        with self._dropped_lock:
            n, self._dropped = self._dropped, 0
        return n

    # ---------------------------------------------------------------- stream thread

    def _set_state(self, event: LinkEvent) -> None:
        event = LinkEvent(event.state, event.detail, event.retry_in, time.monotonic())
        self.state = event
        self._events.append(event)

    def _run(self, address: str, ids: tuple[int, ...], stop: threading.Event) -> None:
        pb2, pb2_grpc = self.stubs.pb2, self.stubs.pb2_grpc
        self.log.info("client", f"connecting to {address} ({len(ids)} frame IDs)")
        while not stop.is_set():
            self._set_state(LinkEvent(LinkState.CONNECTING, address))
            channel = grpc.insecure_channel(address)
            attempt_done = threading.Event()
            received = threading.Event()
            opened: float | None = None
            reason = ""
            try:
                if not self._wait_ready(channel, stop):
                    reason = "" if stop.is_set() else f"cannot reach {address} within {self.ready_timeout:g} s"
                else:
                    stub = pb2_grpc.CanBridgeServiceStub(channel)
                    self._call = stub.Subscribe(self._requests(pb2, ids, stop, attempt_done))
                    if stop.is_set():  # stop() ran before _call was visible to it
                        self._call.cancel()
                    self._set_state(LinkEvent(LinkState.LIVE, address))
                    self.log.info("client", f"connected to {address}")
                    opened = time.monotonic()
                    self._receive(self._call, received)
                    reason = "stream closed by can-bridge"
            except grpc.RpcError as e:
                code = e.code() if hasattr(e, "code") else None
                if code == grpc.StatusCode.CANCELLED and stop.is_set():
                    break
                details = e.details() if hasattr(e, "details") else str(e)
                reason = f"{code.name if code else 'ERROR'}: {details}"
            except Exception as e:  # noqa: BLE001 - keep the thread alive, report, retry
                reason = f"{type(e).__name__}: {e}"
            finally:
                attempt_done.set()
                self._call = None
                _close(channel)
            if stop.is_set():
                break
            # Subscribe returns before the server answers, so a rejected call looks opened: only a
            # stream that delivered a frame or stayed up resets the backoff.
            if received.is_set() or (opened is not None and time.monotonic() - opened >= STABLE_S):
                self.backoff.reset()
            delay = self.backoff.next()
            self.log.warn("client", f"stream to {address} failed ({reason}); retrying in {delay:.1f} s")
            self._set_state(LinkEvent(LinkState.RETRYING, reason, delay))
            stop.wait(delay)
        self.log.info("client", f"disconnected from {address}")

    def _wait_ready(self, channel: grpc.Channel, stop: threading.Event) -> bool:
        future = grpc.channel_ready_future(channel)
        deadline = time.monotonic() + self.ready_timeout
        try:
            while not stop.is_set():
                try:
                    future.result(timeout=min(POLL_S, max(0.0, deadline - time.monotonic())))
                    return True
                except grpc.FutureTimeoutError:
                    if time.monotonic() >= deadline:
                        return False
            return False
        finally:
            future.cancel()

    @staticmethod
    def _requests(pb2, ids, stop: threading.Event, attempt_done: threading.Event) -> Iterator:
        yield pb2.SubscribeRequest(add=pb2.Subscription(ids=ids))
        # Keep our side of the stream open until this attempt ends; returning would half-close it.
        while not (stop.is_set() or attempt_done.is_set()):
            attempt_done.wait(POLL_S)

    def _receive(self, call, received: threading.Event) -> None:
        intake, convert, limit = self.intake, instance_from_proto, self.max_pending
        for resp in call:
            if not received.is_set():
                received.set()
            if len(intake) >= limit:
                with self._dropped_lock:
                    self._dropped += 1
                continue
            intake.append(convert(resp))
