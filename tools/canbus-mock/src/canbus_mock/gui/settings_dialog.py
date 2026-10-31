"""Settings: phosphor colour, CRT effect, nominal bitrate."""

from __future__ import annotations

from PySide6.QtGui import QColor, QIntValidator
from PySide6.QtWidgets import (
    QCheckBox,
    QColorDialog,
    QComboBox,
    QDialog,
    QDialogButtonBox,
    QHBoxLayout,
    QLabel,
    QPushButton,
    QVBoxLayout,
    QWidget,
)

from canbus_mock.gui.theme import BACKGROUND, PRESETS, Theme

BITRATES = (125_000, 250_000, 500_000, 1_000_000)


def section(text: str) -> QLabel:
    label = QLabel(f"[ {text.upper()} ]")
    label.setProperty("role", "section")
    return label


class SettingsDialog(QDialog):
    def __init__(self, theme: Theme, bitrate: int, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self.setWindowTitle("Settings")
        self.setMinimumWidth(420)
        self._phosphor = theme.phosphor

        layout = QVBoxLayout(self)
        layout.setContentsMargins(16, 8, 16, 16)
        layout.setSpacing(8)

        layout.addWidget(section("Phosphor"))
        row = QHBoxLayout()
        self._swatches: list[QPushButton] = []
        for name, color in PRESETS.items():
            b = QPushButton(f"■ {name}")
            b.setCheckable(True)
            b.setStyleSheet(
                f"QPushButton {{ color: {color}; }}"
                f"QPushButton:checked {{ background: {color}; color: {BACKGROUND}; border-color: {color}; }}"
            )
            b.clicked.connect(lambda _=False, c=color: self._pick(c))
            row.addWidget(b)
            self._swatches.append(b)
        custom = QPushButton("Custom…")
        custom.clicked.connect(self._custom)
        row.addWidget(custom)
        layout.addLayout(row)
        self._current = QLabel()
        self._current.setProperty("role", "hint")
        layout.addWidget(self._current)

        layout.addWidget(section("Display"))
        self._crt = QCheckBox("CRT glow and scanlines")
        self._crt.setChecked(theme.crt)
        layout.addWidget(self._crt)

        layout.addWidget(section("Bus"))
        brow = QHBoxLayout()
        brow.addWidget(QLabel("Nominal bitrate"))
        self._bitrate = QComboBox()
        self._bitrate.setEditable(True)
        self._bitrate.lineEdit().setValidator(QIntValidator(10_000, 8_000_000, self))
        for b in BITRATES:
            self._bitrate.addItem(str(b))
        self._bitrate.setCurrentText(str(bitrate))
        brow.addWidget(self._bitrate, 1)
        brow.addWidget(QLabel("bit/s"))
        layout.addLayout(brow)
        hint = QLabel("Used for the bus-load estimate only; configure real interfaces with ip link.")
        hint.setProperty("role", "hint")
        hint.setWordWrap(True)
        layout.addWidget(hint)

        layout.addStretch(1)
        buttons = QDialogButtonBox(QDialogButtonBox.StandardButton.Save | QDialogButtonBox.StandardButton.Cancel)
        buttons.accepted.connect(self.accept)
        buttons.rejected.connect(self.reject)
        layout.addWidget(buttons)
        self._pick(self._phosphor)

    def _pick(self, color: str) -> None:
        self._phosphor = color
        for b, preset in zip(self._swatches, PRESETS.values()):
            b.setChecked(preset.lower() == color.lower())
        self._current.setText(f"Current colour {color}")

    def _custom(self) -> None:
        color = QColorDialog.getColor(QColor(self._phosphor), self, "Phosphor colour")
        if color.isValid():
            self._pick(color.name())

    def result_values(self) -> tuple[Theme, int]:
        try:
            bitrate = max(10_000, int(self._bitrate.currentText()))
        except ValueError:
            bitrate = 500_000
        return Theme(self._phosphor, self._crt.isChecked()), bitrate
