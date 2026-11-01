import time

from canbus_viewer.core.formatting import (
    format_age,
    format_delta_ms,
    format_id,
    format_number,
    format_rate,
    format_raw,
    format_time,
    format_value,
    format_value_detailed,
)
from canbus_viewer.core.frames import Signal


def test_format_id_standard_and_extended():
    assert format_id(0x41) == "041"
    assert format_id(0x7FF) == "7FF"
    assert format_id(0x18FF50E5) == "18FF50E5"
    assert format_id(0x800) == "00000800"


def test_format_number_six_significant_digits_without_trailing_zeros():
    assert format_number(0.0) == "0"
    assert format_number(-0.0) == "0"
    assert format_number(42.0) == "42"
    assert format_number(12.5) == "12.5"
    assert format_number(0.1 + 0.2) == "0.3"
    assert format_number(3.14159265) == "3.14159"
    assert format_number(-273.15) == "-273.15"
    assert format_number(0.001234) == "0.001234"
    assert format_number(1234567.0) == "1234567"
    assert format_number(123456.78) == "123457"


def test_format_number_uses_exponent_only_at_extremes():
    assert format_number(1.5e12) == "1.5e+12"
    assert format_number(0.0000123) == "1.23e-05"
    assert format_number(float("nan")) == "nan"


def test_format_value_prefers_label():
    assert format_value(Signal("PRND", 0.0, "", "P")) == "P"
    assert format_value(Signal("Speed", 42.5, "km/h", "")) == "42.5"
    assert format_value_detailed(Signal("PRND", 0.0, "", "P")) == "P (0)"
    assert format_value_detailed(Signal("Speed", 42.5, "km/h", "")) == "42.5"


def test_format_rate_and_age():
    assert format_rate(None) == "—"
    assert format_rate(99.96) == "100.0"
    assert format_rate(1234.5) == "1,234.5"
    assert format_age(None) == "—"
    assert format_age(70_000_000) == "0.07 s"
    assert format_age(12_340_000_000) == "12.3 s"
    assert format_age(252 * 10**9) == "4m12s"
    assert format_age(3720 * 10**9) == "1h02m"


def test_format_raw_and_delta():
    assert format_raw(b"\x01\xab\x00") == "01 AB 00"
    assert format_raw(b"") == "—"
    assert format_delta_ms(10_123_456) == "10.123"
    assert format_delta_ms(None) == ""


def test_format_time_is_local_with_millis():
    ns = 1_700_000_000_123_456_789
    expected = time.strftime("%H:%M:%S", time.localtime(ns // 10**9)) + ".123"
    assert format_time(ns) == expected
