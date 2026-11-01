"""Paints warn/error cells in reverse video.

The theme's `::item` stylesheet rules make Qt ignore a model's BackgroundRole while still
honouring ForegroundRole, which would draw dark text on a dark cell. Cells whose model returns
a BackgroundRole colour are therefore painted here; all others use the normal styled path.
Text goes in the rect the styled path would use, so painted and styled cells line up. A selected
painted cell keeps its colours and gets a background-coloured rule along its top and bottom
edges, so a selected row stays visible across reverse-video cells.
"""

from __future__ import annotations

from PySide6.QtCore import Qt
from PySide6.QtGui import QColor
from PySide6.QtWidgets import QApplication, QStyle, QStyledItemDelegate, QStyleOptionViewItem

from canbus_viewer.gui.theme import BACKGROUND

SELECTED_RULE = 2  # px


class StateDelegate(QStyledItemDelegate):
    def paint(self, painter, option, index) -> None:
        bg = index.data(Qt.ItemDataRole.BackgroundRole)
        if not isinstance(bg, QColor):
            super().paint(painter, option, index)
            return
        opt = QStyleOptionViewItem(option)
        self.initStyleOption(opt, index)
        style = opt.widget.style() if opt.widget else QApplication.style()
        rect = style.subElementRect(QStyle.SubElement.SE_ItemViewItemText, opt, opt.widget)
        margin = style.pixelMetric(QStyle.PixelMetric.PM_FocusFrameHMargin, None, opt.widget) + 1  # as QCommonStyle
        rect.adjust(margin, 0, -margin, 0)
        fg = index.data(Qt.ItemDataRole.ForegroundRole)
        text = opt.fontMetrics.elidedText(opt.text, Qt.TextElideMode.ElideRight, rect.width())
        painter.save()
        painter.fillRect(option.rect, bg)
        if opt.state & QStyle.StateFlag.State_Selected:
            r = option.rect
            painter.fillRect(r.left(), r.top(), r.width(), SELECTED_RULE, QColor(BACKGROUND))
            painter.fillRect(r.left(), r.bottom() - SELECTED_RULE + 1, r.width(), SELECTED_RULE, QColor(BACKGROUND))
        painter.setPen(fg if isinstance(fg, QColor) else option.palette.text().color())
        painter.drawText(rect, opt.displayAlignment, text)
        painter.restore()
