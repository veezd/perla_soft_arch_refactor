"""Settings: phosphor colour, CRT effect, history depth per frame."""

from __future__ import annotations

from PySide6.QtGui import QColor
from PySide6.QtWidgets import (
    QCheckBox,
    QColorDialog,
    QDialog,
    QDialogButtonBox,
    QHBoxLayout,
    QLabel,
    QPushButton,
    QSpinBox,
    QVBoxLayout,
    QWidget,
)

from canbus_viewer.core.store import MAX_DEPTH
from canbus_viewer.gui.layout import section
from canbus_viewer.gui.theme import BACKGROUND, PRESETS, Theme


class SettingsDialog(QDialog):
    def __init__(self, theme: Theme, depth: int, parent: QWidget | None = None) -> None:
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
            b = QPushButton(f"█ {name}")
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

        layout.addWidget(section("History"))
        hrow = QHBoxLayout()
        hrow.addWidget(QLabel("Instances kept per frame"))
        self._depth = QSpinBox()
        self._depth.setRange(1, MAX_DEPTH)
        self._depth.setValue(depth)
        hrow.addWidget(self._depth, 1)
        layout.addLayout(hrow)
        hint = QLabel("Shown in each frame's History window. Lowering it trims the histories already kept.")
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
        return Theme(self._phosphor, self._crt.isChecked()), self._depth.value()
