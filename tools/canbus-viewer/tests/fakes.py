"""In-process can-bridge and helpers shared by the client and GUI tests."""

import threading
import time
from concurrent import futures

import grpc

TS_SECONDS = 1_700_000_000


def wait_for(cond, timeout=5.0):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if cond():
            return True
        time.sleep(0.01)
    return False


def frame_response(pb2, frame_id=0x3E1, source=1, nanos=5):
    resp = pb2.SubscribeResponse(source=source)
    f = resp.frame
    f.id = frame_id
    f.name = "Dashboard_Control"
    f.raw_data = b"\x00\x2a"
    f.timestamp.seconds = TS_SECONDS
    f.timestamp.nanos = nanos
    f.signals.add(name="PRND", value=0.0, label="P")
    f.signals.add(name="Speed", value=42.5, unit="km/h")
    return resp


class FakeBridge:
    """In-process can-bridge: records requests, streams whatever is put in `outbox`."""

    def __init__(self, stubs, port=0, fail_first=0):
        self.stubs = stubs
        self.requests = []
        self.outbox = []
        self.streams = 0
        self.fail_first = fail_first
        self._lock = threading.Lock()
        self.server = grpc.server(futures.ThreadPoolExecutor(max_workers=8))
        servicer = type("S", (stubs.pb2_grpc.CanBridgeServiceServicer,), {"Subscribe": self._subscribe})()
        stubs.pb2_grpc.add_CanBridgeServiceServicer_to_server(servicer, self.server)
        self.port = self.server.add_insecure_port(f"localhost:{port}")
        self.server.start()

    @property
    def address(self):
        return f"localhost:{self.port}"

    def _subscribe(self, request_iterator, context):
        with self._lock:
            self.streams += 1
            n = self.streams
        first = next(request_iterator)
        self.requests.append(first)
        if n <= self.fail_first:
            context.abort(grpc.StatusCode.UNAVAILABLE, "can-bridge is shutting down")
        sent = 0
        while context.is_active():
            while sent < len(self.outbox):
                yield self.outbox[sent]
                sent += 1
            time.sleep(0.01)

    def stop(self):
        self.server.stop(grace=None)
