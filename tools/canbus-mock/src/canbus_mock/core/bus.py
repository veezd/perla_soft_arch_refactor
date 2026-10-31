"""SocketCAN output and CAN interface discovery."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path

import can

from canbus_mock.core.engine import SendError
from canbus_mock.core.frames import OutFrame

ARPHRD_CAN = 280  # covers both can* and vcan*
IFF_UP = 0x1


@dataclass(frozen=True)
class Interface:
    name: str
    up: bool


def list_interfaces(sys_net: Path = Path("/sys/class/net")) -> list[Interface]:
    found = []
    try:
        entries = sorted(sys_net.iterdir())
    except OSError:
        return []
    for d in entries:
        try:
            if int((d / "type").read_text()) != ARPHRD_CAN:
                continue
            # vcan reports operstate "unknown" even when up, so use the IFF_UP flag
            up = bool(int((d / "flags").read_text(), 16) & IFF_UP)
        except (OSError, ValueError):
            continue
        found.append(Interface(d.name, up))
    return found


class SocketCanSink:
    def __init__(self, channel: str) -> None:
        try:
            self._bus = can.Bus(interface="socketcan", channel=channel)
        except (can.CanError, OSError, ValueError) as e:
            raise SendError(f"cannot open {channel}: {e}") from None

    def send(self, frame: OutFrame) -> None:
        msg = can.Message(
            arbitration_id=frame.arbitration_id,
            is_extended_id=frame.is_extended,
            data=frame.data,
            dlc=len(frame.data),
        )
        try:
            self._bus.send(msg, timeout=0.05)
        except (can.CanError, OSError) as e:
            raise SendError(str(e)) from None

    def close(self) -> None:
        self._bus.shutdown()
