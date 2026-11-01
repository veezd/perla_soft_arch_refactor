import json

import pytest

from canbus_mock.core.generator import GeneratorConfig, default_plan
from canbus_mock.core.profiles import PROFILE_VERSION, load_profile, save_profile
from canbus_mock.core.values import Constant, Random


def test_roundtrip(tmp_path, test_dbc):
    motor = (
        default_plan(test_dbc.frame("Motor"))
        .with_source("Speed", Constant(12.5))
        .with_source("Torque", Random(-5.0, 5.0))
        .with_period(0.05)
    )
    plans = {"Motor": motor, "NoCycle": default_plan(test_dbc.frame("NoCycle"))}
    config = GeneratorConfig(mode="sequential", order=("Motor", "NoCycle"), gap_s=0.02, repeat=False, count=7, phase="aligned")
    path = tmp_path / "p.json"
    save_profile(path, config, plans)
    assert json.loads(path.read_text())["version"] == PROFILE_VERSION
    config2, plans2, errors = load_profile(path, test_dbc)
    assert (config2, plans2, errors) == (config, plans, [])


def test_stale_profile_entries_rejected_individually(tmp_path, test_dbc):
    path = tmp_path / "p.json"
    path.write_text(json.dumps({
        "version": 1, "mode": "periodic", "order": ["Gone", "Motor"], "gap_ms": 10, "repeat": True, "count": 100,
        "frames": {
            "Gone": {"period_ms": 100, "signals": {}},
            "Motor": {"period_ms": 100, "signals": {
                "Nope": {"kind": "constant", "value": 1},
                "Speed": {"kind": "constant", "value": 900},
                "Gear": {"kind": "random", "min": 1, "max": 2},
            }},
        },
    }))
    config, plans, errors = load_profile(path, test_dbc)
    assert config.order == ("Motor",)
    assert set(plans) == {"Motor"}
    motor = test_dbc.frame("Motor")
    assert plans["Motor"].sources["Speed"] == Constant(motor.signal("Speed").default())
    assert plans["Motor"].sources["Gear"] == Random(1, 2)
    assert len(errors) == 3
    assert any("Gone" in e for e in errors) and any("Nope" in e for e in errors) and any("Speed" in e for e in errors)


def test_bad_period_falls_back_to_default(tmp_path, test_dbc):
    path = tmp_path / "p.json"
    path.write_text(json.dumps({"version": 1, "order": ["Motor"], "frames": {"Motor": {"period_ms": -5}}}))
    _, plans, errors = load_profile(path, test_dbc)
    assert plans["Motor"].period_s == 0.1 and len(errors) == 1


@pytest.mark.parametrize("text", ["not json", json.dumps({"version": 99}), json.dumps([1])])
def test_unreadable_or_wrong_version_raises(tmp_path, test_dbc, text):
    path = tmp_path / "p.json"
    path.write_text(text)
    with pytest.raises(ValueError):
        load_profile(path, test_dbc)


def test_profile_without_phase_defaults_to_spread(tmp_path, test_dbc):
    path = tmp_path / "p.json"
    path.write_text(json.dumps({"version": 1, "order": ["Motor"]}))
    config, _, errors = load_profile(path, test_dbc)
    assert config.phase == "spread" and errors == []
