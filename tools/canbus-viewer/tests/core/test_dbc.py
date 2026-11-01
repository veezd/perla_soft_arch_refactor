from pathlib import Path

import pytest

from canbus_viewer.core.dbc import (
    NO_SENDER_GROUP,
    DbcError,
    find_repo_dbc,
    load_dbc,
    parse_dbc,
)

SAMPLE = """VERSION ""

NS_ :
\tBO_TX_BU_
\tSG_MUL_VAL_

BU_: Pedals Charger1

BO_ 65 Pedals_JTSN_WORKS: 8 Pedals
 SG_ Steering : 0|16@1+ (0.1,0) [0|0] "deg" Vector__XXX

BO_ 2566869221 Charger1_STATIC_OUT: 8 Charger1
BO_ 13 CoolingCabinManual: 8 Vector__XXX
BO_ oops broken line
BO_ 0 Zero_Dlc: 0 Pedals
"""


def test_parses_id_name_sender_from_bo_lines():
    frames, skipped = parse_dbc(SAMPLE)
    assert [(f.frame_id, f.name, f.sender) for f in frames] == [
        (0x41, "Pedals_JTSN_WORKS", "Pedals"),
        (0x18FF50E5, "Charger1_STATIC_OUT", "Charger1"),
        (13, "CoolingCabinManual", "Vector__XXX"),
        (0, "Zero_Dlc", "Pedals"),
    ]
    assert skipped == ((14, "BO_ oops broken line"),)


def test_extended_flag_is_masked_off_the_id():
    frames, _ = parse_dbc(SAMPLE)
    charger = frames[1]
    assert charger.extended
    assert charger.frame_id == 0x18FF50E5
    assert not frames[0].extended


def test_group_maps_no_sender_placeholder():
    frames, _ = parse_dbc(SAMPLE)
    assert frames[0].group == "Pedals"
    assert frames[2].group == NO_SENDER_GROUP


def test_load_dbc_indexes_by_id(tmp_path: Path):
    path = tmp_path / "x.dbc"
    path.write_text(SAMPLE)
    dbc = load_dbc(path)
    assert dbc.path == path
    assert dbc.by_id[0x18FF50E5].name == "Charger1_STATIC_OUT"
    assert dbc.ids == (0x41, 0x18FF50E5, 13, 0)


def test_load_dbc_without_frames_is_an_error(tmp_path: Path):
    path = tmp_path / "empty.dbc"
    path.write_text('VERSION ""\n')
    with pytest.raises(DbcError, match="no BO_"):
        load_dbc(path)


def test_load_dbc_missing_file_is_an_error(tmp_path: Path):
    with pytest.raises(DbcError, match="cannot read"):
        load_dbc(tmp_path / "nope.dbc")


def test_find_repo_dbc_walks_up(tmp_path: Path):
    (tmp_path / "can-db").mkdir()
    (tmp_path / "can-db" / "CAN_DB.dbc").write_text(SAMPLE)
    deep = tmp_path / "tools" / "canbus-viewer"
    deep.mkdir(parents=True)
    assert find_repo_dbc(deep) == tmp_path / "can-db" / "CAN_DB.dbc"


def test_repo_dbc_loads_all_frames():
    path = find_repo_dbc(Path(__file__))
    assert path is not None
    dbc = load_dbc(path)
    assert len(dbc.frames) == 117
    assert dbc.skipped == ()
    assert len(set(dbc.ids)) == 117
