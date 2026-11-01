import threading

import pytest

from canbus_viewer.core.backoff import Backoff
from canbus_viewer.core.client import BridgeClient, LinkState, instance_from_proto
from canbus_viewer.core.frames import Source
from canbus_viewer.core.log import Level, LogBook
from tests.fakes import TS_SECONDS, FakeBridge, frame_response, wait_for


@pytest.fixture
def make_client(stubs):
    clients = []

    def make(**kw):
        kw.setdefault("backoff", Backoff(initial=0.05, maximum=0.1))
        c = BridgeClient(stubs, LogBook(), **kw)
        clients.append(c)
        return c

    yield make
    for c in clients:
        c.stop()


def test_instance_from_proto(stubs):
    inst = instance_from_proto(frame_response(stubs.pb2, source=2, nanos=123))
    assert inst.frame_id == 0x3E1
    assert inst.name == "Dashboard_Control"
    assert inst.source == Source.TX
    assert inst.timestamp_ns == TS_SECONDS * 10**9 + 123
    assert inst.raw == b"\x00\x2a"
    assert [(s.name, s.value, s.unit, s.label) for s in inst.signals] == [
        ("PRND", 0.0, "", "P"),
        ("Speed", 42.5, "km/h", ""),
    ]


def test_unspecified_source_maps_to_unknown(stubs):
    assert instance_from_proto(frame_response(stubs.pb2, source=0)).source == Source.UNKNOWN


def test_subscribes_to_all_ids_with_both_sources_and_receives(stubs, make_client):
    bridge = FakeBridge(stubs)
    bridge.outbox.append(frame_response(stubs.pb2))
    client = make_client()
    client.start(bridge.address, [0x41, 0x18FF50E5])
    assert wait_for(lambda: client.state.state == LinkState.LIVE)
    assert wait_for(lambda: len(client.intake) == 1)
    req = bridge.requests[0]
    assert req.WhichOneof("action") == "add"
    assert list(req.add.ids) == [0x41, 0x18FF50E5]
    assert list(req.add.sources) == []
    assert client.drain()[0].name == "Dashboard_Control"
    assert client.drain() == []
    bridge.stop()


def test_retries_until_the_server_appears(stubs, make_client):
    probe = FakeBridge(stubs)
    port = probe.port
    probe.stop()
    client = make_client()
    client.start(f"localhost:{port}", [1])
    assert wait_for(lambda: client.state.state == LinkState.RETRYING)
    assert client.state.retry_in is not None
    bridge = FakeBridge(stubs, port=port)
    assert wait_for(lambda: client.state.state == LinkState.LIVE)
    assert any(e.level == Level.WARN for e in client.log.entries())
    bridge.stop()


def test_reconnects_after_stream_error_and_resubscribes(stubs, make_client):
    bridge = FakeBridge(stubs, fail_first=1)
    client = make_client()
    client.start(bridge.address, [7])
    assert wait_for(lambda: len(bridge.requests) >= 2 and client.state.state == LinkState.LIVE)
    messages = " ".join(e.message for e in client.log.entries())
    assert "UNAVAILABLE" in messages and "shutting down" in messages
    events = [e.state for e in client.take_events()]
    assert LinkState.RETRYING in events and events[-1] == LinkState.LIVE
    bridge.stop()


def test_stop_goes_offline_and_ends_the_thread(stubs, make_client):
    bridge = FakeBridge(stubs)
    client = make_client()
    client.start(bridge.address, [1])
    assert wait_for(lambda: client.state.state == LinkState.LIVE)
    client.stop()
    assert client.state.state == LinkState.OFFLINE
    assert not client.running
    assert wait_for(lambda: bridge.server is not None and not any(
        t.name.startswith("bridge-client") for t in threading.enumerate()
    ))
    bridge.stop()


def test_overflow_drops_and_counts(stubs, make_client):
    bridge = FakeBridge(stubs)
    bridge.outbox.extend(frame_response(stubs.pb2, nanos=i) for i in range(10))
    client = make_client(max_pending=4)
    client.start(bridge.address, [1])
    assert wait_for(lambda: len(client.intake) == 4 and client.dropped == 6)
    assert client.take_dropped() == 6
    assert client.take_dropped() == 0
    bridge.stop()


def test_backoff_keeps_growing_while_subscribe_is_rejected(stubs, make_client):
    bridge = FakeBridge(stubs, fail_first=100)
    client = make_client(backoff=Backoff(initial=0.1, maximum=1.0))
    client.start(bridge.address, [7])
    retries = []
    assert wait_for(lambda: len(retries.__iadd__(
        [e.retry_in for e in client.take_events() if e.state == LinkState.RETRYING]
    )) >= 3)
    assert retries[:3] == [0.1, 0.2, 0.4]
    bridge.stop()
