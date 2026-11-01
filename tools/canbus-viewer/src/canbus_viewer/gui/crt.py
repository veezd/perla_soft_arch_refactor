"""CRT scanline + vignette overlay. Transparent to input; pixmaps cached and rebuilt only on resize."""

from __future__ import annotations

from PySide6.QtCore import QEvent, QObject, QPointF, Qt
from PySide6.QtGui import QColor, QPainter, QPixmap, QRadialGradient
from PySide6.QtWidgets import QWidget

from canbus_viewer.gui.theme import BACKGROUND

SCANLINE_PERIOD = 3
SCANLINE_ALPHA = 22
VIGNETTE_ALPHA = 110


class CrtOverlay(QWidget):
    def __init__(self, parent: QWidget) -> None:
        super().__init__(parent)
        self.setAttribute(Qt.WidgetAttribute.WA_TransparentForMouseEvents)
        self.setAttribute(Qt.WidgetAttribute.WA_NoSystemBackground)
        self.setAttribute(Qt.WidgetAttribute.WA_TranslucentBackground)
        self.setFocusPolicy(Qt.FocusPolicy.NoFocus)
        self._scanline = self._make_scanline()
        self._layer: QPixmap | None = None  # scanlines + vignette, flattened once per size
        parent.installEventFilter(self)
        self.setGeometry(parent.rect())
        self.raise_()

    def set_enabled(self, enabled: bool) -> None:
        self.setVisible(enabled)

    def eventFilter(self, obj: QObject, event: QEvent) -> bool:
        if obj is self.parent() and event.type() == QEvent.Type.Resize:
            self.setGeometry(self.parentWidget().rect())
            self._layer = None
            self.raise_()
        return False

    def paintEvent(self, event) -> None:
        if self._layer is None or self._layer.size() != self.size():
            self._layer = self._make_layer()
        p = QPainter(self)
        p.drawPixmap(event.rect(), self._layer, event.rect())  # one blit of the dirty rect

    @staticmethod
    def _make_scanline() -> QPixmap:
        pm = QPixmap(8, SCANLINE_PERIOD)
        pm.fill(Qt.GlobalColor.transparent)
        p = QPainter(pm)
        color = QColor(BACKGROUND)
        color.setAlpha(SCANLINE_ALPHA * 4)
        p.setPen(color)
        p.drawLine(0, SCANLINE_PERIOD - 1, 7, SCANLINE_PERIOD - 1)
        p.end()
        return pm

    def _make_layer(self) -> QPixmap:
        pm = QPixmap(self.size())
        pm.fill(Qt.GlobalColor.transparent)
        tiles = QPainter(pm)
        tiles.drawTiledPixmap(pm.rect(), self._scanline)
        tiles.end()
        w, h = self.width(), self.height()
        g = QRadialGradient(QPointF(w / 2, h / 2), max(w, h) * 0.75)
        edge = QColor(BACKGROUND)
        edge.setAlpha(VIGNETTE_ALPHA)
        g.setColorAt(0.0, QColor(0, 0, 0, 0))
        g.setColorAt(0.65, QColor(0, 0, 0, 0))
        g.setColorAt(1.0, edge)
        p = QPainter(pm)
        p.fillRect(pm.rect(), g)
        p.end()
        return pm
