"""Two-handle horizontal slider over integer positions."""

from __future__ import annotations

from PySide6.QtCore import QRect, QSize, Qt, Signal
from PySide6.QtGui import QPainter
from PySide6.QtWidgets import QSizePolicy, QWidget

from canbus_mock.gui.theme import BORDER, DISABLED, TEXT, current_theme, shade

HANDLE_W = 8
HANDLE_H = 16


class RangeSlider(QWidget):
    rangeChanged = Signal(int, int)  # while dragging
    rangeCommitted = Signal(int, int)  # on release / key press

    def __init__(self, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self._min, self._max = 0, 100
        self._lo, self._hi = 0, 100
        self._active = 0  # 0 = low handle, 1 = high handle
        self._dragging = False
        self.setFocusPolicy(Qt.FocusPolicy.StrongFocus)
        self.setSizePolicy(QSizePolicy.Policy.Expanding, QSizePolicy.Policy.Fixed)

    def sizeHint(self) -> QSize:
        return QSize(200, HANDLE_H + 8)

    def set_bounds(self, minimum: int, maximum: int) -> None:
        self._min, self._max = minimum, max(maximum, minimum)
        self.set_range(self._lo, self._hi)

    def set_range(self, lo: int, hi: int) -> None:
        lo = min(max(lo, self._min), self._max)
        hi = min(max(hi, lo), self._max)
        self._lo, self._hi = lo, hi
        self.update()

    def range(self) -> tuple[int, int]:
        return self._lo, self._hi

    def _x(self, value: int) -> int:
        span = max(self._max - self._min, 1)
        usable = self.width() - HANDLE_W
        return round((value - self._min) / span * usable) + HANDLE_W // 2

    def _value(self, x: int) -> int:
        usable = max(self.width() - HANDLE_W, 1)
        frac = min(max((x - HANDLE_W // 2) / usable, 0.0), 1.0)
        return round(self._min + frac * (self._max - self._min))

    def paintEvent(self, event) -> None:
        theme = current_theme()
        on = shade(theme, TEXT if self.isEnabled() else DISABLED)
        p = QPainter(self)
        cy = self.height() // 2
        p.fillRect(QRect(HANDLE_W // 2, cy - 1, self.width() - HANDLE_W, 2), shade(theme, BORDER))
        x_lo, x_hi = self._x(self._lo), self._x(self._hi)
        p.fillRect(QRect(x_lo, cy - 1, x_hi - x_lo, 2), on)
        for i, x in enumerate((x_lo, x_hi)):
            rect = QRect(x - HANDLE_W // 2, cy - HANDLE_H // 2, HANDLE_W, HANDLE_H)
            p.fillRect(rect, on)
            if self.hasFocus() and i == self._active:
                p.setPen(on)
                p.drawRect(rect.adjusted(-2, -2, 1, 1))

    def mousePressEvent(self, event) -> None:
        if not self.isEnabled():
            return
        x = event.position().x()
        self._active = 0 if abs(x - self._x(self._lo)) <= abs(x - self._x(self._hi)) else 1
        if self._lo == self._hi:
            self._active = 0 if x < self._x(self._lo) else 1
        self._dragging = True
        self._move_active(self._value(int(x)))

    def mouseMoveEvent(self, event) -> None:
        if self._dragging:
            self._move_active(self._value(int(event.position().x())))

    def mouseReleaseEvent(self, event) -> None:
        if self._dragging:
            self._dragging = False
            self.rangeCommitted.emit(self._lo, self._hi)

    def keyPressEvent(self, event) -> None:
        step = max((self._max - self._min) // 100, 1)
        key = event.key()
        if key == Qt.Key.Key_Tab and not self._active:
            self._active = 1
        elif key in (Qt.Key.Key_Left, Qt.Key.Key_Down):
            self._move_active((self._hi, self._lo)[self._active == 0] - step)
        elif key in (Qt.Key.Key_Right, Qt.Key.Key_Up):
            self._move_active((self._hi, self._lo)[self._active == 0] + step)
        else:
            super().keyPressEvent(event)
            return
        self.update()
        self.rangeCommitted.emit(self._lo, self._hi)

    def _move_active(self, value: int) -> None:
        if self._active == 0:
            self._lo = min(max(value, self._min), self._hi)
        else:
            self._hi = max(min(value, self._max), self._lo)
        self.update()
        self.rangeChanged.emit(self._lo, self._hi)
