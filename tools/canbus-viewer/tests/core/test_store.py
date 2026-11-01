from canbus_viewer.core.frames import FrameInstance, Signal, Source
from canbus_viewer.core.log import Level, LogBook
from canbus_viewer.core.store import RATE_WINDOW_NS, FrameStore

S = 10**9
T0 = 1_700_000_000 * S


def inst(frame_id=0x41, ts=T0, source=Source.RX, raw=b"\x01", name="Pedals", signals=(Signal("Steering", 1.0, "deg"),)):
    return FrameInstance(frame_id, name, source, ts, raw, signals)


def make(depth=3, known=None, now=T0):
    log = LogBook()
    clock = {"now": now}
    store = FrameStore(depth=depth, log=log, known=known, clock_ns=lambda: clock["now"])
    return store, log, clock


def test_first_arrival_order_and_new_ids():
    store, _, _ = make()
    r1 = store.ingest([inst(0x41), inst(0x3E1, name="Dash"), inst(0x41, ts=T0 + 1)])
    assert r1.new_ids == [0x41, 0x3E1]
    assert r1.changed_ids == {0x41, 0x3E1}
    r2 = store.ingest([inst(0x10, name="X"), inst(0x41, ts=T0 + 2)])
    assert r2.new_ids == [0x10]
    assert store.order == [0x41, 0x3E1, 0x10]


def test_latest_count_and_bounded_history_with_sequence_numbers():
    store, _, _ = make(depth=3)
    store.ingest([inst(ts=T0 + i, raw=bytes([i])) for i in range(5)])
    state = store.get(0x41)
    assert state.count == 5
    assert state.latest.raw == b"\x04"
    assert [(seq, i.raw) for seq, i in state.history] == [(3, b"\x02"), (4, b"\x03"), (5, b"\x04")]


def test_set_depth_trims_and_grows_keeping_newest():
    store, _, _ = make(depth=3)
    store.ingest([inst(ts=T0 + i, raw=bytes([i])) for i in range(5)])
    store.set_depth(2)
    assert [seq for seq, _ in store.get(0x41).history] == [4, 5]
    store.set_depth(10)
    store.ingest([inst(ts=T0 + 10, raw=b"\x0a")])
    assert [seq for seq, _ in store.get(0x41).history] == [4, 5, 6]


def test_before_history_is_the_instance_just_evicted():
    store, _, _ = make(depth=3)
    store.ingest([inst(ts=T0 + i, raw=bytes([i])) for i in range(3)])
    assert store.get(0x41).before_history is None  # nothing evicted yet: the oldest shown is #1
    store.ingest([inst(ts=T0 + 3, raw=b"\x03"), inst(ts=T0 + 4, raw=b"\x04")])
    seq, before = store.get(0x41).before_history
    assert (seq, before.raw) == (2, b"\x01")


def test_set_depth_keeps_before_history_adjacent_to_the_oldest_kept():
    store, _, _ = make(depth=3)
    store.ingest([inst(ts=T0 + i, raw=bytes([i])) for i in range(5)])
    store.set_depth(2)
    assert store.get(0x41).before_history[0] == 3
    store.set_depth(10)
    assert store.get(0x41).before_history[0] == 3


def test_set_known_checks_frames_already_received():
    store, log, _ = make(known=None)
    store.ingest([inst(0x41, name="Pedals"), inst(0x42, name="Old")])
    store.set_known({0x42: "New"})
    messages = [e.message for e in log.entries() if e.level == Level.WARN]
    assert any("041" in m and "not in the DBC" in m for m in messages)
    assert any("'Old'" in m and "'New'" in m for m in messages)


def test_exact_duplicate_of_latest_per_source_is_dropped():
    store, _, _ = make()
    a = inst(ts=T0, source=Source.RX)
    b = inst(ts=T0, source=Source.TX)
    store.ingest([a, b])
    r = store.ingest([inst(ts=T0, source=Source.RX), inst(ts=T0, source=Source.TX), inst(ts=T0 + 1)])
    assert r.duplicates == 2
    assert store.get(0x41).count == 3


def test_same_timestamp_different_data_is_not_a_duplicate():
    store, _, _ = make()
    store.ingest([inst(raw=b"\x01")])
    r = store.ingest([inst(raw=b"\x02")])
    assert r.duplicates == 0 and store.get(0x41).count == 2


def test_rate_over_window_and_none_when_stale():
    store, _, clock = make(depth=10)
    store.ingest([inst(ts=T0 + i * S // 10, raw=bytes([i])) for i in range(11)])  # 10 Hz for 1 s
    clock["now"] = T0 + S
    assert abs(store.rate(0x41) - 10.0) < 1e-9
    clock["now"] = T0 + S + RATE_WINDOW_NS + 1
    assert store.rate(0x41) is None


def test_rate_ignores_instances_older_than_the_window():
    store, _, clock = make(depth=10)
    store.ingest([inst(ts=T0 - 60 * S, raw=b"\xff")])  # snapshot frame from a minute ago
    store.ingest([inst(ts=T0 + i * S // 2, raw=bytes([i])) for i in range(3)])  # 2 Hz
    clock["now"] = T0 + S
    assert abs(store.rate(0x41) - 2.0) < 1e-9


def test_rate_needs_two_instances():
    store, _, _ = make()
    store.ingest([inst()])
    assert store.rate(0x41) is None


def test_age_from_bridge_timestamp_clamped_at_zero():
    store, _, clock = make()
    store.ingest([inst(ts=T0)])
    clock["now"] = T0 + 2 * S
    assert store.age_ns(0x41) == 2 * S
    clock["now"] = T0 - S
    assert store.age_ns(0x41) == 0


def test_unknown_id_and_name_mismatch_warn_once():
    store, log, _ = make(known={0x41: "Pedals"})
    store.ingest([inst(0x99, name="Mystery"), inst(0x99, name="Mystery", ts=T0 + 1)])
    store.ingest([inst(0x41, name="Pedalz"), inst(0x41, name="Pedalz", ts=T0 + 1)])
    warns = [e.message for e in log.entries() if e.level == Level.WARN]
    assert len(warns) == 2
    assert "099" in warns[0] and "not in the DBC" in warns[0]
    assert "Pedalz" in warns[1] and "Pedals" in warns[1]


def test_timestamp_going_backwards_warns_once_per_connection():
    store, log, _ = make()
    store.ingest([inst(ts=T0 + 10), inst(ts=T0 + 5, raw=b"\x02"), inst(ts=T0 + 4, raw=b"\x03")])
    assert sum("backwards" in e.message for e in log.entries()) == 1
    store.new_connection()
    store.ingest([inst(ts=T0 + 3, raw=b"\x04")])
    assert sum("backwards" in e.message for e in log.entries()) == 2


def test_clock_skew_warns_once_per_connection():
    store, log, _ = make(now=T0)
    store.ingest([inst(ts=T0 + 2 * S), inst(ts=T0 + 3 * S, raw=b"\x02")])
    assert sum("clock" in e.message for e in log.entries()) == 1


def test_clear_forgets_everything():
    store, _, _ = make()
    store.ingest([inst()])
    store.clear()
    assert store.order == [] and store.get(0x41) is None
    assert store.ingest([inst()]).new_ids == [0x41]
