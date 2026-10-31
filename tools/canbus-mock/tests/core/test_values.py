import random

import pytest

from canbus_mock.core.dbc import ValidationError
from canbus_mock.core.values import Constant, Random, default_source, draw, make_constant, make_random


def test_make_constant_validates_and_quantizes(motor):
    with pytest.raises(ValidationError):
        make_constant(motor.signal("Speed"), 600)
    assert make_constant(motor.signal("Speed"), "1.26").value == pytest.approx(1.3)


def test_make_random_rejects_inverted_and_out_of_range(motor):
    for lo, hi in ((5, 1), (-1, 5), (0, 501), ("x", 1)):
        with pytest.raises(ValidationError):
            make_random(motor.signal("Speed"), lo, hi)


def test_random_draws_are_quantized_and_cover_every_step(motor):
    s = motor.signal("Speed")
    r = make_random(s, 1, 2)
    rng = random.Random(1)
    vals = {draw(r, s, rng) for _ in range(1000)}
    assert min(vals) >= 1 and max(vals) <= 2
    assert all(abs(v * 10 - round(v * 10)) < 1e-9 for v in vals)
    assert len(vals) == 11


def test_random_with_offset_and_signed(motor):
    t = motor.signal("Torque")  # scale .5 offset -10
    rng = random.Random(0)
    vals = {draw(make_random(t, -11, -10), t, rng) for _ in range(200)}
    assert vals == {-11.0, -10.5, -10.0}


def test_enum_random_picks_named_values(motor):
    g = motor.signal("Gear")
    rng = random.Random(0)
    assert {draw(make_random(g, 1, 2), g, rng) for _ in range(100)} == {1, 2}


def test_enum_random_with_no_named_value_in_range_is_rejected(test_dbc):
    raw = test_dbc.frame("NoCycle").signal("Raw")  # named values 0 and 100 only
    with pytest.raises(ValidationError):
        make_random(raw, 1, 99)


def test_constant_draw_and_default(motor):
    s = motor.signal("Temp")
    assert draw(Constant(5.0), s, random.Random()) == 5.0
    assert default_source(s) == Constant(0.0)
    assert isinstance(make_random(s, 0, 1), Random)
