"""Raw SocketCAN writer (stdlib only, same layout as tools/canbus-mock/core/bus.py)."""

from __future__ import annotations

import socket
import struct

CAN_EFF_FLAG = 0x80000000
SEND_TIMEOUT_S = 0.2
_CAN_FRAME = struct.Struct("=IB3x8s")  # struct can_frame: id, dlc, pad, data[8]


class CanTxError(Exception):
    pass


def pack_frame(can_id: int, extended: bool, data: bytes) -> bytes:
    if len(data) > 8:
        raise CanTxError("classic CAN frame carries at most 8 bytes")
    return _CAN_FRAME.pack(can_id | CAN_EFF_FLAG if extended else can_id, len(data), data.ljust(8, b"\0"))


class CanSender:
    def __init__(self, channel: str) -> None:
        if not channel.startswith("vcan"):
            # The test writes fake RPM and fault frames. Never to a real bus.
            raise CanTxError(f"refusing to send on {channel!r}: only vcan* interfaces are allowed")
        try:
            self._sock = socket.socket(socket.AF_CAN, socket.SOCK_RAW, socket.CAN_RAW)
            self._sock.settimeout(SEND_TIMEOUT_S)
            self._sock.bind((channel,))
        except OSError as e:
            raise CanTxError(f"cannot open {channel}: {e.strerror or e}") from None

    def send(self, can_id: int, extended: bool, data: bytes) -> None:
        try:
            self._sock.send(pack_frame(can_id, extended, data))
        except OSError as e:
            raise CanTxError(f"send failed: {e.strerror or e}") from None

    def close(self) -> None:
        self._sock.close()
