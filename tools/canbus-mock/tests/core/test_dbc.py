from pathlib import Path

import pytest

from canbus_mock.core.dbc import Dbc, ValidationError, find_repo_dbc


def test_frame_metadata(test_dbc):
    c = test_dbc.frame("Charger_OUT")
    assert (c.frame_id, c.is_extended, c.cycle_time_ms) == (0x18FF50E5, True, 1000)
    assert c.senders == ("NodeB",)
    assert test_dbc.frame("NoCycle").cycle_time_ms is None
    assert test_dbc.frame("Pedals_END").length == 0


def test_unknown_frame_raises_key_error(test_dbc):
    with pytest.raises(KeyError):
        test_dbc.frame("Nope")


def test_allowed_range_uses_dbc_min_max(motor):
    s = motor.signal("Speed")
    assert (s.allowed_min, s.allowed_max) == (0, 500)


def test_allowed_range_falls_back_to_raw_bits(motor, test_dbc):
    t = motor.signal("Torque")  # signed 16 bit, scale .5, offset -10, [0|0] -> no DBC range
    assert (t.allowed_min, t.allowed_max) == (-32768 * 0.5 - 10, 32767 * 0.5 - 10)
    r = test_dbc.frame("NoCycle").signal("Raw")
    assert (r.allowed_min, r.allowed_max) == (0, 65535)


def test_validate_quantizes_to_resolution(motor):
    assert motor.signal("Speed").validate("12.34") == pytest.approx(12.3)
    assert motor.signal("Torque").validate(1.3) == pytest.approx(1.5)


def test_validate_rejects_out_of_range_and_garbage(motor):
    s = motor.signal("Speed")
    for bad in (500.1, -0.1, "abc", "", float("nan"), float("inf")):
        with pytest.raises(ValidationError):
            s.validate(bad)


def test_validate_edge_never_rounds_outside_range(motor):
    assert motor.signal("Speed").validate(499.99) <= 500
    assert motor.signal("Speed").validate(500) == 500


def test_enum_choices_and_default(motor):
    g = motor.signal("Gear")
    assert dict(g.choices) == {0: "P", 1: "R", 2: "N", 3: "D"}
    assert motor.signal("Temp").default() == 0  # 0 is inside [-40, 215]
    assert motor.signal("Speed").choices == {}


def test_default_clamps_zero_into_range(test_dbc, tmp_path):
    text = (Path(__file__).parents[1] / "fixtures" / "test.dbc").read_text()
    text = text.replace("[-40|215]", "[10|215]")
    p = tmp_path / "x.dbc"
    p.write_text(text)
    assert Dbc.load(p).frame("Motor").signal("Temp").default() == 10


def test_encode_roundtrip_and_dlc0(test_dbc, motor):
    data = motor.encode(motor.default_values() | {"Speed": 12.3})
    assert len(data) == 8 and data[:2] == (123).to_bytes(2, "little")
    assert test_dbc.frame("Pedals_END").encode({}) == b""


def test_encode_missing_signal_raises(motor):
    with pytest.raises(ValidationError):
        motor.encode({"Speed": 1})


def test_load_missing_file_raises_dbc_error(tmp_path):
    from canbus_mock.core.dbc import DbcError

    with pytest.raises(DbcError):
        Dbc.load(tmp_path / "missing.dbc")


def test_repo_dbc_loads():
    path = find_repo_dbc(Path(__file__))
    assert path is not None
    dbc = Dbc.load(path)
    assert len(dbc.frames) == 117
