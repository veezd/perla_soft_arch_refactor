"""Paints warn/error cells in reverse video.

The theme's `::item` stylesheet rules make Qt ignore a model's BackgroundRole while still
honouring ForegroundRole, which would draw dark text on a dark cell. Cells whose model returns
a BackgroundRole colour are therefore painted here; all others use the normal styled path.
"""

from __future__ import annotations

from PySide6.QtCore import Qt
from PySide6.QtGui import QColor
from PySide6.QtWidgets import QStyledItemDelegate

CELL_PADDING = 6


class StateDelegate(QStyledItemDelegate):
    def paint(self, painter, option, index) -> None:
        bg = index.data(Qt.ItemDataRole.BackgroundRole)
        if not isinstance(bg, QColor):
            super().paint(painter, option, index)
            return
        fg = index.data(Qt.ItemDataRole.ForegroundRole)
        rect = option.rect.adjusted(CELL_PADDING, 0, -CELL_PADDING, 0)
        text = option.fontMetrics.elidedText(str(index.data() or ""), Qt.TextElideMode.ElideRight, rect.width())
        painter.save()
        painter.fillRect(option.rect, bg)
        painter.setPen(fg if isinstance(fg, QColor) else option.palette.text().color())
        painter.drawText(rect, Qt.AlignmentFlag.AlignVCenter | Qt.AlignmentFlag.AlignLeft, text)
        painter.restore()
