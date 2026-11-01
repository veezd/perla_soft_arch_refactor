import random

import pytest

from canbus_mock.core.dbc import ValidationError
from canbus_mock.core.generator import (
    DEFAULT_PERIOD_S,
    GeneratorConfig,
    LivePlans,
    default_plan,
    make_schedule,
    render,
)
from canbus_mock.core.values import Constant


@pytest.fixture
def plans(test_dbc):
    return LivePlans({f.name: default_plan(f) for f in test_dbc.frames})


def take(s, n):
    out = []
    for _ in range(n):
        item = s.peek()
        if item is None:
            break
        out.append((round(item.at, 9), item.frame.name))
        s.advance()
    return out


def test_default_plan_periods(test_dbc):
    assert default_plan(test_dbc.frame("Motor")).period_s == 0.1
    assert default_plan(test_dbc.frame("NoCycle")).period_s == DEFAULT_PERIOD_S


def test_periodic_interleaves_by_period(plans):
    s = make_schedule(GeneratorConfig(order=("Motor", "Charger_OUT")), plans, random.Random(0))
    sent = take(s, 11)
    assert [a for a, n in sent if n == "Charger_OUT"] == [0.0]
    assert [a for a, n in sent if n == "Motor"][:3] == [0.0, 0.1, 0.2]


def test_periodic_period_change_applies_on_next_send(plans):
    s = make_schedule(GeneratorConfig(order=("Motor", "Charger_OUT")), plans, random.Random(0))
    take(s, 2)  # Motor@0, Charger@0
    plans.set("Motor", plans["Motor"].with_period(0.5))
    assert take(s, 1) == [(0.5, "Motor")]


def test_sequential_order_and_repeat_off(plans):
    cfg = GeneratorConfig(mode="sequential", order=("NoCycle", "Motor"), gap_s=0.01, repeat=False)
    assert take(make_schedule(cfg, plans, random.Random(0)), 10) == [(0.0, "NoCycle"), (0.01, "Motor")]


def test_sequential_repeat_on_wraps(plans):
    cfg = GeneratorConfig(mode="sequential", order=("NoCycle", "Motor"), gap_s=0.01)
    names = [n for _, n in take(make_schedule(cfg, plans, random.Random(0)), 5)]
    assert names == ["NoCycle", "Motor", "NoCycle", "Motor", "NoCycle"]


def test_random_count_when_repeat_off(plans):
    cfg = GeneratorConfig(mode="random", order=("NoCycle", "Motor"), gap_s=0.02, repeat=False, count=5)
    sent = take(make_schedule(cfg, plans, random.Random(0)), 50)
    assert [a for a, _ in sent] == [0.0, 0.02, 0.04, 0.06, 0.08]
    assert {n for _, n in sent} <= {"NoCycle", "Motor"}


def test_random_repeat_on_is_endless_and_uses_all_frames(plans):
    cfg = GeneratorConfig(mode="random", order=("NoCycle", "Motor"), repeat=True, count=1)
    assert {n for _, n in take(make_schedule(cfg, plans, random.Random(0)), 200)} == {"NoCycle", "Motor"}


def test_peek_is_idempotent(plans):
    s = make_schedule(GeneratorConfig(mode="random", order=("NoCycle", "Motor")), plans, random.Random(0))
    assert s.peek() is s.peek()


def test_live_source_swap_changes_next_render(plans):
    s = make_schedule(GeneratorConfig(order=("Motor",)), plans, random.Random(0))
    take(s, 1)
    plans.set("Motor", plans["Motor"].with_source("Speed", Constant(5.0)))
    assert s.peek().frame.values["Speed"] == 5.0


def test_empty_order_rejected(plans):
    with pytest.raises(ValueError):
        make_schedule(GeneratorConfig(order=()), plans, random.Random(0))


def test_render_encodes_dlc0(plans):
    assert render(plans["Pedals_END"], random.Random(0)).data == b""


def test_with_period_rejects_non_positive(plans):
    for bad in (0, -1, float("nan")):
        with pytest.raises(ValidationError):
            plans["Motor"].with_period(bad)


def test_faster_than_dbc_flag(plans):
    assert plans["Motor"].with_period(0.05).faster_than_dbc
    assert not plans["Motor"].faster_than_dbc
    assert not plans["NoCycle"].with_period(0.001).faster_than_dbc  # no DBC cycle -> never warns


def test_spread_phase_staggers_frames_sharing_a_period(test_dbc):
    plans = LivePlans({f.name: default_plan(f).with_period(0.1) for f in test_dbc.frames})
    order = ("Motor", "Charger_OUT", "NoCycle", "Pedals_END")
    s = make_schedule(GeneratorConfig(order=order), plans, random.Random(0))
    assert take(s, 4) == [(0.0, "Motor"), (0.025, "Charger_OUT"), (0.05, "NoCycle"), (0.075, "Pedals_END")]
    assert take(s, 1) == [(0.1, "Motor")]


def test_spread_groups_by_period(plans):
    # Motor 0.1 s and Charger_OUT 1.0 s are alone in their period groups -> both start at 0
    s = make_schedule(GeneratorConfig(order=("Motor", "Charger_OUT")), plans, random.Random(0))
    assert take(s, 2) == [(0.0, "Motor"), (0.0, "Charger_OUT")]


def test_aligned_phase_starts_everything_at_zero(test_dbc):
    plans = LivePlans({f.name: default_plan(f).with_period(0.1) for f in test_dbc.frames})
    cfg = GeneratorConfig(order=("Motor", "Charger_OUT", "NoCycle"), phase="aligned")
    assert [a for a, _ in take(make_schedule(cfg, plans, random.Random(0)), 3)] == [0.0, 0.0, 0.0]


def test_constant_frames_are_encoded_once(plans):
    s = make_schedule(GeneratorConfig(order=("Motor",)), plans, random.Random(0))
    first = s.peek().frame
    s.advance()
    assert s.peek().frame is first  # same plan object -> cached encoding reused
    s.advance()
    plans.set("Motor", plans["Motor"].with_source("Speed", Constant(7.0)))
    assert s.peek().frame is not first and s.peek().frame.values["Speed"] == 7.0


def test_random_frames_are_re_rendered(test_dbc, plans):
    from canbus_mock.core.values import make_random
    spec = test_dbc.frame("Motor").signal("Speed")
    plans.set("Motor", plans["Motor"].with_source("Speed", make_random(spec, 0, 500)))
    s = make_schedule(GeneratorConfig(order=("Motor",)), plans, random.Random(0))
    values = set()
    for _ in range(20):
        values.add(s.peek().frame.values["Speed"])
        s.advance()
    assert len(values) > 1
