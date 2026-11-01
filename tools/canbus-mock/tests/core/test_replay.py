from datetime import timedelta
from pathlib import Path

import pytest

from canbus_mock.core.frames import OutFrame
from canbus_mock.core.recording import Instance, Recording
from canbus_mock.core.replay import MIN_LOOP_PERIOD_S, ReplayFilter, ReplaySchedule

T0 = 1_787_158_723_000_000_000
MS = 1_000_000


def make_rec(spec):
    """spec: list of (offset_ms, frame name)."""
    instances = tuple(
        Instance(T0 + ms * MS, OutFrame(1, False, b"", name, {})) for ms, name in spec
    )
    return Recording(Path("x.csv"), instances, timedelta(0), {})


@pytest.fixture
def rec():
    return make_rec([(0, "A"), (500, "B"), (2000, "A")])


def take(s, n):
    out = []
    for _ in range(n):
        item = s.peek()
        if item is None:
            break
        out.append(item)
        s.advance()
    return out


def ats(items):
    return [round(i.at, 9) for i in items]


def test_timeline_matches_recorded_gaps(rec):
    assert ats(take(ReplaySchedule(rec), 10)) == [0.0, 0.5, 2.0]


def test_frame_filter(rec):
    items = take(ReplaySchedule(rec, ReplayFilter(frames=frozenset({"A"}))), 10)
    assert [i.frame.name for i in items] == ["A", "A"]
    assert [i.index for i in items] == [0, 1]
    assert ats(items) == [0.0, 2.0]


def test_time_filter_is_inclusive(rec):
    s = ReplaySchedule(rec, ReplayFilter(start_ns=T0 + 400 * MS, end_ns=T0 + 2000 * MS))
    assert s.total == 2
    assert ats(take(s, 10)) == [0.0, 1.5]


def test_peek_is_idempotent_until_advance(rec):
    s = ReplaySchedule(rec)
    assert s.peek() is s.peek()
    s.advance()
    assert s.peek().frame.name == "B"


def test_cycle_continues_with_loop_gap(rec):
    s = ReplaySchedule(rec, cycle=True, loop_gap_s=0.25)
    assert ats(take(s, 4)) == [0.0, 0.5, 2.0, 2.25]
    assert s.loop == 1 and s.position == 1


def test_cycle_zero_span_respects_min_loop_period():
    s = ReplaySchedule(make_rec([(0, "A")]), cycle=True)
    assert ats(take(s, 3)) == [0.0, MIN_LOOP_PERIOD_S, 2 * MIN_LOOP_PERIOD_S]


def test_seek_and_end_without_cycle(rec):
    s = ReplaySchedule(rec)
    s.seek(2)
    assert s.peek().index == 2 and s.peek().at == 2.0
    s.advance()
    assert s.peek() is None and s.position == 3


def test_seek_clamps_and_resets_pending(rec):
    s = ReplaySchedule(rec)
    s.peek()
    s.seek(99)
    assert s.position == 3 and s.peek() is None
    s.seek(-5)
    assert s.position == 0 and s.peek().index == 0


def test_empty_filter_total_zero(rec):
    s = ReplaySchedule(rec, ReplayFilter(frames=frozenset()))
    assert s.total == 0 and s.peek() is None


def test_empty_filter_with_cycle_does_not_spin(rec):
    assert ReplaySchedule(rec, ReplayFilter(frames=frozenset()), cycle=True).peek() is None


def test_instance_lookup_uses_filtered_index(rec):
    s = ReplaySchedule(rec, ReplayFilter(frames=frozenset({"B"})))
    assert s.instance(0).frame.name == "B"
