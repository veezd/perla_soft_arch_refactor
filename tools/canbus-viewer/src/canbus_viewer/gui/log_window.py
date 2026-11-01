"""The log: a strip of per-level counters on the main window and a separate live window, as in canbus-mock."""

from __future__ import annotations

import time

from PySide6.QtCore import (
    QAbstractTableModel,
    QByteArray,
    QModelIndex,
    QSettings,
    QSortFilterProxyModel,
    Qt,
)
from PySide6.QtWidgets import (
    QAbstractItemView,
    QFrame,
    QHBoxLayout,
    QHeaderView,
    QLabel,
    QLineEdit,
    QPushButton,
    QTableView,
    QVBoxLayout,
    QWidget,
)

from canbus_viewer.core.log import Level, LogBook, LogEntry
from canbus_viewer.gui.crt import CrtOverlay
from canbus_viewer.gui.layout import section
from canbus_viewer.gui.theme import current_theme, enable_clear_button, set_state, state_colors
from canbus_viewer.gui.widgets.state_delegate import StateDelegate

COLUMNS = ("TIME", "LEVEL", "SOURCE", "MESSAGE")
STATES = {Level.INFO: "", Level.WARN: "warn", Level.ERROR: "error"}


def format_wall(t: float) -> str:
    return time.strftime("%H:%M:%S", time.localtime(t)) + f".{int(t * 1000) % 1000:03d}"


class LogModel(QAbstractTableModel):
    def __init__(self) -> None:
        super().__init__()
        self._rows: list[tuple[tuple[str, ...], str]] = []  # (cells, state)

    def rowCount(self, parent=QModelIndex()) -> int:
        return 0 if parent.isValid() else len(self._rows)

    def columnCount(self, parent=QModelIndex()) -> int:
        return len(COLUMNS)

    def headerData(self, section, orientation, role=Qt.ItemDataRole.DisplayRole):
        if role == Qt.ItemDataRole.DisplayRole and orientation == Qt.Orientation.Horizontal:
            return COLUMNS[section]
        return None

    def data(self, index, role=Qt.ItemDataRole.DisplayRole):
        cells, state = self._rows[index.row()]
        if role in (Qt.ItemDataRole.DisplayRole, Qt.ItemDataRole.ToolTipRole):
            return cells[index.column()]
        if state and role in (Qt.ItemDataRole.BackgroundRole, Qt.ItemDataRole.ForegroundRole):
            colors = state_colors(state)
            return colors[0] if role == Qt.ItemDataRole.BackgroundRole else colors[1]
        return None

    def append(self, entries: list[LogEntry]) -> None:
        if not entries:
            return
        start = len(self._rows)
        self.beginInsertRows(QModelIndex(), start, start + len(entries) - 1)
        self._rows.extend(
            ((format_wall(e.t), e.level.value, e.source, e.message), STATES[e.level]) for e in entries
        )
        self.endInsertRows()

    def reset_to(self, entries: list[LogEntry]) -> None:
        self.beginResetModel()
        self._rows = []
        self.endResetModel()
        self.append(entries)

    def clear(self) -> None:
        self.reset_to([])


class LogWindow(QWidget):
    """Live, non-modal log window. Rows are only formatted while it is open."""

    def __init__(self, book: LogBook, on_clear, parent: QWidget | None = None) -> None:
        super().__init__(parent, Qt.WindowType.Window)
        self.setWindowTitle("Log — canbus-viewer")
        self.setObjectName("logWindow")
        self.resize(1000, 460)
        self.book = book
        self.model = LogModel()
        self._proxy = QSortFilterProxyModel(self)
        self._proxy.setSourceModel(self.model)
        self._proxy.setFilterKeyColumn(-1)
        self._proxy.setFilterCaseSensitivity(Qt.CaseSensitivity.CaseInsensitive)

        layout = QVBoxLayout(self)
        layout.setContentsMargins(16, 4, 16, 12)
        layout.setSpacing(6)
        layout.addWidget(section("Log"))
        bar = QHBoxLayout()
        bar.setSpacing(6)
        self.freeze = QPushButton("FREEZE")
        self.freeze.setCheckable(True)
        self.freeze.setToolTip("Freeze the view; logging continues")
        self.freeze.toggled.connect(lambda on: None if on else self._reload())
        clear = QPushButton("CLEAR")
        clear.setToolTip("Clear the log and its counters")
        clear.clicked.connect(on_clear)
        self._filter = QLineEdit()
        self._filter.setPlaceholderText("Filter by level, source or text…")
        enable_clear_button(self._filter)
        self._filter.setMinimumWidth(300)
        self._filter.textChanged.connect(self._on_filter)
        self.counters = QLabel()
        self.counters.setProperty("role", "dim")
        bar.addWidget(self.freeze)
        bar.addWidget(clear)
        bar.addWidget(self._filter)
        bar.addStretch(1)
        bar.addWidget(self.counters)
        layout.addLayout(bar)

        self._view = QTableView()
        self._view.setModel(self.model)  # the filter proxy is only attached while a filter is typed
        self._view.setItemDelegate(StateDelegate(self._view))
        self._view.setSelectionBehavior(QAbstractItemView.SelectionBehavior.SelectRows)
        self._view.setShowGrid(False)
        self._view.setWordWrap(False)
        self._view.verticalHeader().hide()
        self._view.verticalHeader().setDefaultSectionSize(20)
        self._view.verticalHeader().setSectionResizeMode(QHeaderView.ResizeMode.Fixed)
        header = self._view.horizontalHeader()
        header.setHighlightSections(False)
        header.setDefaultAlignment(Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter)
        for col, width in enumerate((116, 64, 80)):
            self._view.setColumnWidth(col, width)
        header.setStretchLastSection(True)
        layout.addWidget(self._view, 1)
        self.overlay = CrtOverlay(self)
        self.overlay.set_enabled(current_theme().crt)

    def showEvent(self, event) -> None:
        if not self.freeze.isChecked():
            self._reload()
        super().showEvent(event)

    def hideEvent(self, event) -> None:
        self.model.clear()  # nothing to repaint or re-filter while hidden
        super().hideEvent(event)

    def append(self, entries: list[LogEntry]) -> None:
        if not self.isVisible() or self.freeze.isChecked():
            return
        bar = self._view.verticalScrollBar()
        follow = bar.value() >= bar.maximum() - 2
        self.model.append(entries)
        if follow:
            self._view.scrollToBottom()

    def _reload(self) -> None:
        self.model.reset_to(self.book.entries())
        self._view.scrollToBottom()

    def _on_filter(self, text: str) -> None:
        self._proxy.setFilterFixedString(text)
        wanted = self._proxy if text else self.model
        if self._view.model() is not wanted:
            self._view.setModel(wanted)


class LogStrip(QFrame):
    """Always-visible counters of accumulated log entries; OPEN LOG shows the window."""

    def __init__(self, book: LogBook, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self.setProperty("role", "strip")
        self.book = book
        self.window = LogWindow(book, self.clear, parent)

        row = QHBoxLayout(self)
        row.setContentsMargins(12, 2, 8, 2)
        row.setSpacing(10)
        title = QLabel("[ LOG ]")
        title.setProperty("role", "section")
        title.setStyleSheet("padding: 0;")
        row.addWidget(title)
        self._labels: dict[Level, QLabel] = {}
        for level, text in ((Level.INFO, "info"), (Level.WARN, "warn"), (Level.ERROR, "err")):
            label = QLabel()
            label.setProperty("prefix", text)
            label.setStyleSheet("padding: 1px 6px;")
            row.addWidget(label)
            self._labels[level] = label
        row.addStretch(1)
        self.open_btn = QPushButton("OPEN LOG")
        self.open_btn.setToolTip("Show warnings, errors and other events in a separate window (Ctrl+L)")
        self.open_btn.setShortcut("Ctrl+L")
        self.open_btn.clicked.connect(self.show_window)
        row.addWidget(self.open_btn)
        self.update_counts()

    def show_window(self) -> None:
        self.window.show()
        self.window.raise_()
        self.window.activateWindow()

    def append(self, entries: list[LogEntry]) -> None:
        if entries:
            self.window.append(entries)
            self.update_counts()

    def update_counts(self) -> None:
        counts = self.book.counts()
        for level, label in self._labels.items():
            n = counts[level]
            label.setText(f"{label.property('prefix')} {n:,}")
            set_state(label, STATES[level] if n else "")
        self.window.counters.setText(" · ".join(lab.text() for lab in self._labels.values()))

    def clear(self) -> None:
        self.book.clear()
        self.window.model.clear()
        self.update_counts()

    def refresh_theme(self) -> None:
        self.window.overlay.set_enabled(current_theme().crt)

    def save_state(self, s: QSettings) -> None:
        s.setValue("log/geometry", self.window.saveGeometry())
        s.setValue("log/open", self.window.isVisible())

    def restore_state(self, s: QSettings) -> None:
        geometry = s.value("log/geometry")
        if isinstance(geometry, QByteArray):
            self.window.restoreGeometry(geometry)
        if str(s.value("log/open", "false")).lower() == "true":
            self.show_window()
