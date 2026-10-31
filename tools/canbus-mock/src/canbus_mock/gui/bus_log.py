"""candump-style log of transmitted frames: a capped ring buffer model and its dock."""

from __future__ import annotations

from PySide6.QtCore import QAbstractTableModel, QModelIndex, QSortFilterProxyModel, Qt
from PySide6.QtWidgets import (
    QAbstractItemView,
    QDockWidget,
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
from canbus_mock.gui.theme import state_colors

COLUMNS = ("TIME", "ID", "FRAME", "DLC", "DATA", "SIGNALS", "FLAG")
MAX_ROWS = 5000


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
        if overflow > 0:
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

    def _row(self, r: TxRecord) -> tuple[tuple[str, ...], str]:
        f = r.frame
        if r.error:
            flag, state = f"[X] {r.error}", "error"
        elif r.late_s > LATE_THRESHOLD_S:
            flag, state = f"[!] late {r.late_s * 1000:.1f} ms", "warn"
        else:
            flag, state = "", ""
        cells = (
            f"{r.t - self._t0:11.4f}",
            format_id(f.arbitration_id, f.is_extended),
            f.name,
            str(len(f.data)),
            format_data(f.data),
            format_values(f.values),
            flag,
        )
        return cells, state


class BusLogDock(QDockWidget):
    def __init__(self, parent: QWidget | None = None) -> None:
        super().__init__("[ BUS LOG ]", parent)
        self.setObjectName("busLog")
        self.setFeatures(QDockWidget.DockWidgetFeature.DockWidgetMovable)
        self.model = BusLogModel()
        self._proxy = QSortFilterProxyModel(self)
        self._proxy.setSourceModel(self.model)
        self._proxy.setFilterKeyColumn(-1)
        self._proxy.setFilterCaseSensitivity(Qt.CaseSensitivity.CaseInsensitive)

        body = QWidget()
        layout = QVBoxLayout(body)
        layout.setContentsMargins(8, 6, 8, 8)
        layout.setSpacing(6)
        bar = QHBoxLayout()
        bar.setSpacing(6)
        self._pause = QPushButton("FREEZE")
        self._pause.setCheckable(True)
        self._pause.setToolTip("Freeze the view; sending continues")
        clear = QPushButton("CLEAR")
        clear.clicked.connect(self.model.clear)
        self._filter = QLineEdit()
        self._filter.setPlaceholderText("Filter by frame, ID or signal…")
        self._filter.setClearButtonEnabled(True)
        self._filter.setMaximumWidth(320)
        self._filter.textChanged.connect(self._proxy.setFilterFixedString)
        self.counters = QLabel()
        self.counters.setProperty("role", "dim")
        bar.addWidget(self._pause)
        bar.addWidget(clear)
        bar.addWidget(self._filter)
        bar.addStretch(1)
        bar.addWidget(self.counters)
        layout.addLayout(bar)

        self._view = QTableView()
        self._view.setModel(self._proxy)
        self._view.setSelectionBehavior(QAbstractItemView.SelectionBehavior.SelectRows)
        self._view.setShowGrid(False)
        self._view.setWordWrap(False)
        self._view.verticalHeader().hide()
        self._view.verticalHeader().setDefaultSectionSize(20)
        header = self._view.horizontalHeader()
        header.setHighlightSections(False)
        header.setDefaultAlignment(Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter)
        for col, width in enumerate((96, 92, 210, 40, 200, 0, 170)):
            if width:
                self._view.setColumnWidth(col, width)
        header.setSectionResizeMode(5, QHeaderView.ResizeMode.Stretch)
        layout.addWidget(self._view, 1)
        self.setWidget(body)
        self.set_counters(0, 0, 0, 0)

    def append(self, records: list[TxRecord]) -> None:
        if self._pause.isChecked():
            return
        bar = self._view.verticalScrollBar()
        follow = bar.value() >= bar.maximum() - 2
        self.model.append(records)
        if follow:
            self._view.scrollToBottom()

    def set_counters(self, fps: float, sent: int, late: int, errors: int) -> None:
        self.counters.setText(f"{fps:,.0f} fps · sent {sent:,} · late {late:,} · errors {errors:,}")
