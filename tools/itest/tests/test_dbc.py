import pytest

from itest.dbc import Dbc, DbcError
from itest.frames import SpecError, encode_spec, parse_spec

DBC = """
BO_ 422 EngineLeft_STATIC_TPDO1: 8 EngineLeft
 SG_ LeftMotorRPM : 0|16@1- (1,0) [-30000|30000] "rpm" Vector__XXX
 SG_ LeftMotorVoltage : 32|16@1+ (0.01,0) [0|10500] "V" Vector__XXX

BO_ 140 BMSMaster_JK_Pack: 8 BMSMaster
 SG_ BMSMaster_JK_PackVoltage : 0|16@1+ (0.01,0) [0|100] "V" Vector__XXX
 SG_ BMSMaster_JK_PackCurrent : 16|16@1- (0.1,0) [-350|350] "A" Vector__XXX

BO_ 994 Dashboard_Lights: 1 Dashboard
 SG_ TurnSignal_Left : 3|2@1+ (1,0) [0|3] ""  LightsFR
 SG_ Emergency : 7|1@1+ (1,0) [0|1] ""  LightsFR

BO_ 1120 MPPT_NODE: 8 MPPT

BO_ 2566869221 Ext_Frame: 8 X
 SG_ Big : 0|8@0+ (1,0) [0|255] "" Vector__XXX
"""


@pytest.fixture
def dbc():
    return Dbc.parse(DBC)


def test_negative_rpm_is_twos_complement(dbc):
    can_id, ext, data = dbc.encode("EngineLeft_STATIC_TPDO1", {"LeftMotorRPM": -1})
    assert (can_id, ext) == (422, False)
    assert data == bytes([0xFF, 0xFF, 0, 0, 0, 0, 0, 0])


def test_scale_and_signed_current(dbc):
    _, _, data = dbc.encode("BMSMaster_JK_Pack", {"BMSMaster_JK_PackVoltage": 98, "BMSMaster_JK_PackCurrent": -20})
    assert data[:4] == bytes([0x48, 0x26, 0x38, 0xFF])  # 9800, -200


def test_bit_packing_in_a_one_byte_frame(dbc):
    _, _, data = dbc.encode("Dashboard_Lights", {"TurnSignal_Left": 2, "Emergency": 1})
    assert data == bytes([(2 << 3) | (1 << 7)])


def test_out_of_range_value_is_an_error(dbc):
    with pytest.raises(DbcError):
        dbc.encode("Dashboard_Lights", {"Emergency": 2})


def test_unknown_names_are_errors(dbc):
    with pytest.raises(DbcError):
        dbc.encode("Nope", {})
    with pytest.raises(DbcError):
        dbc.encode("Dashboard_Lights", {"Nope": 1})


def test_big_endian_signal_is_refused_not_guessed(dbc):
    with pytest.raises(DbcError):
        dbc.encode("Ext_Frame", {"Big": 1})


def test_extended_id_is_split_from_the_flag(dbc):
    msg = dbc.message("Ext_Frame")
    assert msg.extended and msg.can_id == 2566869221 & 0x1FFFFFFF


def test_raw_spec_for_a_signal_less_frame(dbc):
    spec = parse_spec("MPPT_NODE:raw=0100000000000000")
    assert encode_spec(dbc, spec) == (1120, False, bytes([1, 0, 0, 0, 0, 0, 0, 0]))


def test_spec_parsing_errors():
    for bad in ("", "X", "X:", "X:a", "X:a=b", "X:raw=zz"):
        with pytest.raises(SpecError):
            parse_spec(bad)
