"""candump-style log of transmitted frames: a capped ring buffer model and its dock."""

from __future__ import annotations

from collections import deque

from PySide6.QtCore import QAbstractTableModel, QByteArray, QModelIndex, QSettings, QSortFilterProxyModel, Qt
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

from canbus_mock.core.engine import LATE_THRESHOLD_S, TxRecord
from canbus_mock.gui.crt import CrtOverlay
from canbus_mock.gui.mode_view import section
from canbus_mock.gui.theme import current_theme, state_colors
from canbus_mock.gui.widgets.state_delegate import StateDelegate

COLUMNS = ("TIME", "ID", "FRAME", "DLC", "DATA", "SIGNALS", "FLAG")
MAX_ROWS = 5000
TRIM_SLACK = 1000  # trim old rows in one chunk once the log exceeds MAX_ROWS by this much


def format_id(arbitration_id: int, extended: bool) -> str:
    return f"{arbitration_id:08X}x" if extended else f"{arbitration_id:03X}"


def format_data(data: bytes) -> str:
    return " ".join(f"{b:02X}" for b in data) or "—"


def format_values(values) -> str:
    return "  ".join(f"{k}={v:g}" for k, v in values.items())


class BusLogModel(QAbstractTableModel):
    def __init__(self) -> None:
        super().__init__()
        self._rows: list[tuple[tuple[str, ...], str]] = []  # (cells, state)
        self._t0: float | None = None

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
        if role == Qt.ItemDataRole.DisplayRole:
            return cells[index.column()]
        if state and role in (Qt.ItemDataRole.BackgroundRole, Qt.ItemDataRole.ForegroundRole):
            colors = state_colors(state)
            return colors[0] if role == Qt.ItemDataRole.BackgroundRole else colors[1]
        return None

    def append(self, records: list[TxRecord]) -> None:
        if not records:
            return
        if self._t0 is None:
            self._t0 = records[0].t
        new = [self._row(r) for r in records[-MAX_ROWS:]]
        overflow = len(self._rows) + len(new) - MAX_ROWS
        if overflow > TRIM_SLACK:
            self.beginRemoveRows(QModelIndex(), 0, overflow - 1)
            del self._rows[:overflow]
            self.endRemoveRows()
        start = len(self._rows)
        self.beginInsertRows(QModelIndex(), start, start + len(new) - 1)
        self._rows.extend(new)
        self.endInsertRows()

    def clear(self) -> None:
        self.beginResetModel()
        self._rows.clear()
        self._t0 = None
        self.endResetModel()

    def reset_to(self, records) -> None:
        self.clear()
        self.append(list(records))

    def _row(self, r: TxRecord) -> tuple[tuple[str, ...], str]:
        f = r.frame
        if r.error:
            flag, state = f"[X] {r.error}", "error"
        elif r.late_s > LATE_THRESHOLD_S:
            flag, state = f"[!] late {r.late_s * 1000:.1f} ms", "warn"
        else:
            flag, state = "", ""
        cells = (
            f"{r.t - self._t0:.4f}",
            format_id(f.arbitration_id, f.is_extended),
            f.name,
            str(len(f.data)),
            format_data(f.data),
            format_values(f.values),
            flag,
        )
        return cells, state


class BusLogWindow(QWidget):
    """Live, non-modal log window. Rows are only formatted while it is open."""

    def __init__(self, history: deque[TxRecord], parent: QWidget | None = None) -> None:
        super().__init__(parent, Qt.WindowType.Window)
        self.setWindowTitle("Bus log")
        self.setObjectName("busLogWindow")
        self.resize(1100, 520)
        self._history = history
        self.model = BusLogModel()
        self._proxy = QSortFilterProxyModel(self)
        self._proxy.setSourceModel(self.model)
        self._proxy.setFilterKeyColumn(-1)
        self._proxy.setFilterCaseSensitivity(Qt.CaseSensitivity.CaseInsensitive)

        layout = QVBoxLayout(self)
        layout.setContentsMargins(16, 4, 16, 12)
        layout.setSpacing(6)
        layout.addWidget(section("Bus log"))
        bar = QHBoxLayout()
        bar.setSpacing(6)
        self.freeze = QPushButton("FREEZE")
        self.freeze.setCheckable(True)
        self.freeze.setToolTip("Freeze the view; sending continues")
        self.freeze.toggled.connect(lambda on: None if on else self.model.reset_to(self._history))
        clear = QPushButton("CLEAR")
        clear.clicked.connect(self._clear)
        self._filter = QLineEdit()
        self._filter.setPlaceholderText("Filter by frame, ID or signal…")
        self._filter.setClearButtonEnabled(True)
        self._filter.setMaximumWidth(320)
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
        for col, width in enumerate((96, 92, 210, 40, 200, 0, 170)):
            if width:
                self._view.setColumnWidth(col, width)
        header.setSectionResizeMode(5, QHeaderView.ResizeMode.Stretch)
        layout.addWidget(self._view, 1)
        self.overlay = CrtOverlay(self)
        self.overlay.set_enabled(current_theme().crt)

    def showEvent(self, event) -> None:
        if not self.freeze.isChecked():
            self.model.reset_to(self._history)
            self._view.scrollToBottom()
        super().showEvent(event)

    def hideEvent(self, event) -> None:
        self.model.clear()  # nothing to repaint or re-filter while hidden
        super().hideEvent(event)

    def append(self, records: list[TxRecord]) -> None:
        if not self.isVisible() or self.freeze.isChecked():
            return
        bar = self._view.verticalScrollBar()
        follow = bar.value() >= bar.maximum() - 2
        self.model.append(records)
        if follow:
            self._view.scrollToBottom()

    def _on_filter(self, text: str) -> None:
        self._proxy.setFilterFixedString(text)
        wanted = self._proxy if text else self.model
        if self._view.model() is not wanted:
            self._view.setModel(wanted)

    def _clear(self) -> None:
        self._history.clear()
        self.model.clear()


class BusLogStrip(QFrame):
    """Thin always-visible summary of the bus log; OPEN LOG shows the live window."""

    def __init__(self, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self.setProperty("role", "strip")
        self.history: deque[TxRecord] = deque(maxlen=MAX_ROWS)
        self.window = BusLogWindow(self.history, parent)

        row = QHBoxLayout(self)
        row.setContentsMargins(12, 2, 8, 2)
        row.setSpacing(12)
        title = QLabel("[ BUS LOG ]")
        title.setProperty("role", "section")
        title.setStyleSheet("padding: 0;")
        self.counters = QLabel()
        self.last = QLabel()
        self.last.setProperty("role", "dim")
        self.open_btn = QPushButton("OPEN LOG")
        self.open_btn.setToolTip("Show every transmitted frame in a separate window")
        self.open_btn.clicked.connect(self.show_window)
        row.addWidget(title)
        row.addWidget(self.counters)
        row.addWidget(self.last, 1)
        row.addWidget(self.open_btn)
        self.set_counters(0, 0, 0, 0)

    def show_window(self) -> None:
        self.window.show()
        self.window.raise_()
        self.window.activateWindow()

    def append(self, records: list[TxRecord]) -> None:
        if not records:
            return
        self.history.extend(records)
        f = records[-1].frame
        self.last.setText(f"last {format_id(f.arbitration_id, f.is_extended)} {f.name}")
        self.window.append(records)

    def set_counters(self, fps: float, sent: int, late: int, errors: int) -> None:
        text = f"{fps:,.0f} fps · sent {sent:,} · late {late:,} · errors {errors:,}"
        self.counters.setText(text)
        self.window.counters.setText(text)

    def refresh_theme(self) -> None:
        self.window.overlay.set_enabled(current_theme().crt)

    def save_state(self, s: QSettings) -> None:
        s.setValue("busLog/geometry", self.window.saveGeometry())
        s.setValue("busLog/open", self.window.isVisible())

    def restore_state(self, s: QSettings) -> None:
        geometry = s.value("busLog/geometry")
        if isinstance(geometry, QByteArray):
            self.window.restoreGeometry(geometry)
        if str(s.value("busLog/open", "false")).lower() == "true":
            self.show_window()
