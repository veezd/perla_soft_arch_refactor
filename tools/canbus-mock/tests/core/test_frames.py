import pytest

from canbus_mock.core.frames import build_frame


def test_build_frame_carries_ids_and_values(test_dbc):
    f = build_frame(test_dbc.frame("Charger_OUT"), {"Voltage": 400.0})
    assert (f.arbitration_id, f.is_extended, f.name) == (0x18FF50E5, True, "Charger_OUT")
    assert f.values == {"Voltage": 400.0} and len(f.data) == 8


def test_build_dlc0_frame(test_dbc):
    assert build_frame(test_dbc.frame("Pedals_END"), {}).data == b""


def test_frame_values_are_read_only(test_dbc):
    values = {"Voltage": 1.0}
    f = build_frame(test_dbc.frame("Charger_OUT"), values)
    values["Voltage"] = 2.0
    assert f.values["Voltage"] == 1.0
    with pytest.raises(TypeError):
        f.values["Voltage"] = 3.0
