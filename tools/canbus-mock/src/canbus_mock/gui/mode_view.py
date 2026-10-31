"""Base class for the REPLAY and GENERATOR views and small shared layout helpers."""

from __future__ import annotations

from typing import Literal

from PySide6.QtCore import QSettings, Signal
from PySide6.QtWidgets import QFrame, QLabel, QWidget

from canbus_mock.core.dbc import Dbc
from canbus_mock.core.engine import TxRecord
from canbus_mock.core.frames import Schedule

RunState = Literal["stopped", "running", "paused"]
PANEL_WIDTH = 340


class ModeView(QWidget):
    """What MainWindow needs from a mode. Structural controls lock in set_run_state."""

    status = Signal(str, str)  # level: "info" | "warn" | "error", text
    load_changed = Signal()
    supports_pause = False

    def build_schedule(self) -> Schedule | None:
        """The schedule to (re)start, or None after emitting a status explaining why."""
        raise NotImplementedError

    def speed(self) -> float:
        return 1.0

    def set_run_state(self, state: RunState) -> None:
        pass

    def reset(self) -> None:
        """STOP pressed: return to the initial position."""

    def on_records(self, records: list[TxRecord]) -> None:
        pass

    def on_finished(self) -> None:
        pass

    def estimated_load(self, bitrate: int) -> float | None:
        return None

    def set_dbc(self, dbc: Dbc) -> None:
        pass

    def save_state(self, settings: QSettings) -> None:
        pass

    def restore_state(self, settings: QSettings) -> None:
        pass


def section(text: str) -> QLabel:
    label = QLabel(f"[ {text.upper()} ]")
    label.setProperty("role", "section")
    return label


def hint(text: str = "") -> QLabel:
    label = QLabel(text)
    label.setProperty("role", "hint")
    label.setWordWrap(True)
    return label


def panel() -> QFrame:
    frame = QFrame()
    frame.setProperty("role", "panel")
    frame.setFixedWidth(PANEL_WIDTH)
    return frame
