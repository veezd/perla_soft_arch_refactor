import pytest

from canbus_mock.core.busload import frame_bits, load_level, load_percent


def test_frame_bits():
    assert frame_bits(8, False) == 135
    assert frame_bits(8, True) == 160
    assert frame_bits(0, False) == 55


def test_load_and_levels():
    assert load_percent([(8, False, 1000)], 500_000) == pytest.approx(27.0)
    assert load_percent([], 500_000) == 0
    assert [load_level(p) for p in (69.9, 70, 100, 100.1)] == ["ok", "warn", "warn", "error"]
