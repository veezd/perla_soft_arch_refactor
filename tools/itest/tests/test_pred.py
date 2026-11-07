import pytest

from itest.pred import PredicateError, parse_conjunction, parse_predicate
from itest.stubs import StubsError, load_stubs
from itest.watch import parse_check

try:
    S = load_stubs()
except StubsError:  # generated code is not committed: scripts/generate.sh
    pytest.skip("tools/grpc-gen is not generated", allow_module_level=True)

import display.v1.display_pb2 as dp  # noqa: E402
import health.v1.health_pb2 as hp  # noqa: E402
import vehicle.v1.vehicle_pb2 as vp  # noqa: E402


def holds(text, msg):
    return all(p.holds(msg) for p in parse_conjunction(text))


def test_numbers_and_tolerance():
    s = vp.Speed(speed_kmh=21.99, valid=True)
    assert holds("speed_kmh ~= 22:0.05 and valid == true", s)
    assert not holds("speed_kmh ~= 23:0.05", s)
    assert holds("speed_kmh >= 21.9 and speed_kmh < 22", s)


def test_enum_short_and_full_names():
    d = dp.DisplayState(gear_freshness=1)
    assert holds("gear_freshness == FRESH", d)
    assert holds("gear_freshness == FRESHNESS_FRESH", d)
    assert holds("gear_freshness != STALE", d)


def test_enum_with_camel_case_type_name():
    h = hp.SystemHealth(overall=hp.HEALTH_STATE_DEGRADED)
    assert holds("overall == DEGRADED", h)


def test_repeated_message_selected_by_service_name():
    h = hp.SystemHealth(services=[
        hp.ServiceSummary(service="can-bridge", state=hp.HEALTH_STATE_OK),
        hp.ServiceSummary(service="vehicle-state", state=hp.HEALTH_STATE_OFFLINE),
    ])
    assert holds("services[vehicle-state].state == OFFLINE", h)
    assert holds("services[can-bridge].state != OFFLINE", h)
    assert not holds("services[nope].state == OK", h)
    assert holds("services[*].state == OFFLINE", h)
    assert holds("services.# == 2", h)


def test_optional_presence():
    v = dp.EnergyView()
    assert holds("consumption_kwh_per_km unset", v)
    v.consumption_kwh_per_km = 0.1
    assert holds("consumption_kwh_per_km set", v)


def test_strings_and_repeated_strings():
    s = dp.SystemView(warnings=["Brak danych z magistrali CAN"])
    assert holds("warnings[*] contains CAN", s)
    assert not holds("warnings[*] contains XYZ", s)


def test_bad_predicates():
    for bad in ("", "x", "x ~= 1", "x == "):
        with pytest.raises(PredicateError):
            parse_predicate(bad)
    with pytest.raises(PredicateError):
        holds("nope == 1", vp.Speed())


def test_check_needs_a_known_kind():
    assert parse_check("display: speed.freshness == FRESH").kind == "display"
    with pytest.raises(PredicateError):
        parse_check("bogus: x == 1")
