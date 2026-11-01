"""Small shared layout helpers, matching canbus-mock's."""

from __future__ import annotations

from PySide6.QtWidgets import QFrame, QLabel

PANEL_WIDTH = 340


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
