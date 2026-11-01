"""Fake can-bridge for manual testing: streams synthetic, already-decoded frames for every DBC frame.

uv run python -m canbus_viewer.devserver [--addr localhost:50051] [--rate 2000] [--dbc PATH]

It speaks the real CanBridgeService protocol (add/remove, snapshot of the latest frame per ID on
add, RX/TX sources), so the viewer cannot tell it from the bridge. Values are random walks within
each signal's DBC range; raw bytes are filler, not an encoding. Frames sent by JETSON (the device
running can-bridge) are published as TRANSMITTED, the rest as RECEIVED.
"""

from __future__ import annotations

import argparse
import queue
import random
import re
import sys
import threading
import time
from concurrent import futures
from dataclasses import dataclass, field
from pathlib import Path

import grpc

from canbus_viewer.core.dbc import ID_MASK, find_repo_dbc
from canbus_viewer.core.stubs import StubsError, find_grpc_gen, load_stubs

DEVICE_NODE = "JETSON"
SUBSCRIBER_BUFFER = 4096
_BO = re.compile(r"BO_\s+(\d+)\s+(\w+)\s*:\s*(\d+)\s+(\w+)")
_SG = re.compile(r'SG_\s+(\w+)\s*:\s*\d+\|(\d+)@\S+\s+\(([^,]+),([^)]+)\)\s+\[([^|]*)\|([^\]]*)\]\s+"([^"]*)"')
_VAL = re.compile(r'VAL_\s+(\d+)\s+(\w+)\s+(.*);')


@dataclass
class FakeSignal:
    name: str
    unit: str
    lo: float
    hi: float
    scale: float
    labels: dict[int, str]
    value: float = 0.0

    def step(self) -> None:
        if self.labels:
            if random.random() < 0.05:
                self.value = float(random.choice(list(self.labels)))
            return
        span = self.hi - self.lo
        self.value = min(self.hi, max(self.lo, self.value + random.gauss(0, span * 0.02)))
        self.value = round(self.value / self.scale) * self.scale if self.scale else self.value


@dataclass
class FakeFrame:
    frame_id: int
    name: str
    dlc: int
    sender: str
    signals: list[FakeSignal] = field(default_factory=list)


def read_dbc(path: Path) -> list[FakeFrame]:
    frames: list[FakeFrame] = []
    by_raw: dict[int, FakeFrame] = {}
    current: FakeFrame | None = None
    labels: dict[tuple[int, str], dict[int, str]] = {}
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        s = line.strip()
        if m := _BO.match(s):
            raw = int(m.group(1))
            current = FakeFrame(raw & ID_MASK, m.group(2), int(m.group(3)), m.group(4))
            frames.append(current)
            by_raw[raw] = current
        elif (m := _SG.match(s)) and current is not None:
            bits, scale, offset = int(m.group(2)), float(m.group(3)), float(m.group(4))
            lo, hi = float(m.group(5) or 0), float(m.group(6) or 0)
            if lo == hi == 0:
                lo, hi = offset, offset + scale * (2 ** min(bits, 16) - 1)
            current.signals.append(FakeSignal(m.group(1), m.group(7), lo, hi, scale, {}, lo))
        elif m := _VAL.match(s):
            pairs = re.findall(r'(-?\d+)\s+"([^"]*)"', m.group(3))
            labels[(int(m.group(1)), m.group(2))] = {int(k): v for k, v in pairs}
    for raw, frame in by_raw.items():
        for sig in frame.signals:
            sig.labels = labels.get((raw, sig.name), {})
            if sig.labels:
                sig.value = float(next(iter(sig.labels)))
    return frames


class Broker:
    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.latest: dict[int, object] = {}
        self.subs: dict[queue.Queue, set[int]] = {}

    def publish(self, resp) -> None:
        with self.lock:
            self.latest[resp.frame.id] = resp
            for q, ids in self.subs.items():
                if resp.frame.id in ids:
                    try:
                        q.put_nowait(resp)
                    except queue.Full:
                        pass


def make_servicer(stubs, broker: Broker):
    pb2_grpc = stubs.pb2_grpc

    class Servicer(pb2_grpc.CanBridgeServiceServicer):
        def Subscribe(self, request_iterator, context):
            q: queue.Queue = queue.Queue(SUBSCRIBER_BUFFER)
            with broker.lock:
                broker.subs[q] = set()

            def read() -> None:
                try:
                    for req in request_iterator:
                        with broker.lock:
                            if req.WhichOneof("action") == "add":
                                broker.subs[q].update(req.add.ids)
                                for i in req.add.ids:
                                    if i in broker.latest:
                                        q.put_nowait(broker.latest[i])
                            elif req.WhichOneof("action") == "remove":
                                broker.subs[q].difference_update(req.remove.ids)
                except grpc.RpcError:
                    pass

            threading.Thread(target=read, daemon=True).start()
            print(f"subscriber connected: {context.peer()}", flush=True)
            try:
                while context.is_active():
                    try:
                        yield q.get(timeout=0.2)
                    except queue.Empty:
                        continue
            finally:
                with broker.lock:
                    broker.subs.pop(q, None)
                print(f"subscriber disconnected: {context.peer()}", flush=True)

    return Servicer()


def generate(stubs, frames: list[FakeFrame], broker: Broker, rate: float, stop: threading.Event) -> None:
    pb2 = stubs.pb2
    period = 1.0 / rate
    deadline = time.monotonic()
    i = 0
    while not stop.is_set():
        frame = frames[i % len(frames)]
        i += 1
        resp = pb2.SubscribeResponse(source=2 if frame.sender == DEVICE_NODE else 1)
        f = resp.frame
        f.id, f.name = frame.frame_id, frame.name
        f.raw_data = random.randbytes(frame.dlc)
        f.timestamp.FromNanoseconds(time.time_ns())
        for sig in frame.signals:
            sig.step()
            f.signals.add(name=sig.name, value=sig.value, unit=sig.unit, label=sig.labels.get(int(sig.value), ""))
        broker.publish(resp)
        deadline += period
        delay = deadline - time.monotonic()
        if delay > 0:
            time.sleep(delay)
        elif delay < -1:
            deadline = time.monotonic()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--addr", default="localhost:50051")
    parser.add_argument("--rate", type=float, default=2000, help="total frames per second")
    parser.add_argument("--dbc", type=Path)
    args = parser.parse_args()
    try:
        stubs = load_stubs(find_grpc_gen(Path(__file__)))
    except StubsError as e:
        print(e, file=sys.stderr)
        return 1
    dbc = args.dbc or find_repo_dbc(Path(__file__))
    if dbc is None:
        print("no DBC: pass --dbc", file=sys.stderr)
        return 1
    frames = read_dbc(dbc)
    broker = Broker()
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=16))
    stubs.pb2_grpc.add_CanBridgeServiceServicer_to_server(make_servicer(stubs, broker), server)
    server.add_insecure_port(args.addr)
    server.start()
    stop = threading.Event()
    threading.Thread(target=generate, args=(stubs, frames, broker, args.rate, stop), daemon=True).start()
    print(f"fake can-bridge on {args.addr}: {len(frames)} frames, {args.rate:g} frames/s. Ctrl+C to stop.", flush=True)
    try:
        server.wait_for_termination()
    except KeyboardInterrupt:
        stop.set()
        server.stop(grace=0.5)
    return 0


if __name__ == "__main__":
    sys.exit(main())
