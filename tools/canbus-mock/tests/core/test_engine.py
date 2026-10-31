import threading
import time

import pytest

from canbus_mock.core.engine import LATE_THRESHOLD_S, SendEngine, SendError
from canbus_mock.core.frames import OutFrame, Scheduled

FRAME = OutFrame(0x100, False, b"\x01", "F", {})


class FakeClock:
    def __init__(self, start=0.0, lag=0.0):
        self.t, self.lag = start, lag

    def now(self):
        return self.t

    def wait_until(self, deadline, cancel):
        if cancel.is_set():
            return False
        self.t = max(self.t, deadline) + self.lag
        return True


class ListSchedule:
    def __init__(self, ats):
        self.ats, self.i = list(ats), 0

    def peek(self):
        return Scheduled(self.ats[self.i], FRAME, self.i) if self.i < len(self.ats) else None

    def advance(self):
        self.i += 1


class ListSink:
    def __init__(self):
        self.sent = []

    def send(self, frame):
        self.sent.append(frame)


class FailingSink:
    def send(self, frame):
        raise SendError("Network is down")


def test_sends_at_recorded_offsets_scaled_by_speed():
    eng, sink = SendEngine(FakeClock(start=100.0)), ListSink()
    eng.run(ListSchedule([0.0, 0.5, 2.0]), sink, speed=2.0)
    records = eng.drain()
    assert [r.t for r in records] == [100.0, 100.25, 101.0]
    assert [r.index for r in records] == [0, 1, 2]
    assert len(sink.sent) == 3 and eng.finished and eng.stats.sent == 3


def test_first_frame_goes_out_immediately():
    eng = SendEngine(FakeClock())
    eng.run(ListSchedule([5.0, 6.0]), ListSink())
    assert [r.t for r in eng.drain()] == [0.0, 1.0]


def test_late_sends_counted_but_sent():
    eng, sink = SendEngine(FakeClock(lag=0.002)), ListSink()
    eng.run(ListSchedule([0.0, 0.1, 0.2]), sink)
    assert eng.stats.late == 3 and len(sink.sent) == 3
    assert all(r.late_s > LATE_THRESHOLD_S for r in eng.drain())


def test_send_errors_counted_and_loop_continues():
    eng = SendEngine(FakeClock())
    eng.run(ListSchedule([0, 0.1, 0.2]), FailingSink())
    records = eng.drain()
    assert eng.stats.errors == 3 and eng.stats.sent == 0
    assert [r.error for r in records] == ["Network is down"] * 3


def test_drain_empties_and_log_is_bounded():
    eng = SendEngine(FakeClock(), log_size=2)
    eng.run(ListSchedule([0, 1, 2]), ListSink())
    assert [r.index for r in eng.drain()] == [1, 2]
    assert eng.drain() == []


def test_stop_interrupts_wait_and_leaves_item_unadvanced():
    eng, sched = SendEngine(), ListSchedule([0.0, 60.0])
    eng.start(sched, ListSink())
    deadline = time.monotonic() + 2
    while eng.stats.sent < 1 and time.monotonic() < deadline:
        time.sleep(0.005)
    t = time.monotonic()
    eng.stop()
    assert time.monotonic() - t < 0.2
    assert not eng.running and not eng.finished
    assert sched.peek().at == 60.0


def test_start_twice_raises():
    eng = SendEngine()
    eng.start(ListSchedule([0.0, 60.0]), ListSink())
    try:
        with pytest.raises(RuntimeError):
            eng.start(ListSchedule([0.0]), ListSink())
    finally:
        eng.stop()


def test_real_clock_hits_deadlines():
    eng = SendEngine()
    eng.start(ListSchedule([0.0, 0.02, 0.04, 0.06]), ListSink())
    deadline = time.monotonic() + 2
    while eng.running and time.monotonic() < deadline:
        time.sleep(0.005)
    records = eng.drain()
    gaps = [b.t - a.t for a, b in zip(records, records[1:])]
    assert eng.finished and all(abs(g - 0.02) < 0.002 for g in gaps)


class ExplodingSchedule(ListSchedule):
    def peek(self):
        if self.i == 1:
            raise ValueError("boom")
        return super().peek()


def test_unexpected_error_stops_run_and_is_reported():
    eng = SendEngine(FakeClock())
    eng.run(ExplodingSchedule([0, 1, 2]), ListSink())
    assert eng.error == "ValueError: boom"
    assert not eng.finished and eng.stats.sent == 1


def test_error_cleared_on_next_run():
    eng = SendEngine(FakeClock())
    eng.run(ExplodingSchedule([0, 1]), ListSink())
    eng.run(ListSchedule([0]), ListSink())
    assert eng.error is None and eng.finished
