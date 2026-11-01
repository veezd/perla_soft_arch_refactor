import struct

from canbus_mock.core.bus import CAN_EFF_FLAG, pack_frame
from canbus_mock.core.frames import OutFrame

FMT = struct.Struct("=IB3x8s")


def test_pack_standard_frame():
    can_id, dlc, data = FMT.unpack(pack_frame(OutFrame(0x3E1, False, b"\x01\x02", "F", {})))
    assert (can_id, dlc, data) == (0x3E1, 2, b"\x01\x02" + bytes(6))


def test_pack_extended_frame_sets_eff_flag():
    can_id, dlc, _ = FMT.unpack(pack_frame(OutFrame(0x18FF50E5, True, bytes(8), "F", {})))
    assert can_id == 0x18FF50E5 | CAN_EFF_FLAG and dlc == 8


def test_pack_dlc0_frame():
    assert FMT.unpack(pack_frame(OutFrame(0x5F, False, b"", "F", {})))[1] == 0
    assert len(pack_frame(OutFrame(0x5F, False, b"", "F", {}))) == 16
