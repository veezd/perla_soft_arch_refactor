"""History of one frame: its last N instances, newest on top, changed signal values in reverse video."""

from __future__ import annotations

from PySide6.QtCore import QAbstractTableModel, QItemSelection, QItemSelectionModel, QModelIndex, Qt, Signal
from PySide6.QtWidgets import (
    QAbstractItemView,
    QHBoxLayout,
    QHeaderView,
    QLabel,
    QPushButton,
    QTableView,
    QVBoxLayout,
    QWidget,
)

from canbus_viewer.core.formatting import (
    format_delta_ms,
    format_id,
    format_raw,
    format_time,
    format_value_detailed,
)
from canbus_viewer.core.store import FrameStore
from canbus_viewer.gui.crt import CrtOverlay
from canbus_viewer.gui.layout import section
from canbus_viewer.gui.theme import DIM, current_theme, shade, state_colors
from canbus_viewer.gui.widgets.state_delegate import StateDelegate

FIXED = ("#", "TIME", "Δt ms", "SRC", "DLC", "RAW")
FIXED_WIDTHS = (64, 116, 84, 44, 44, 200)
RIGHT_COLUMNS = (0, 2, 4)


class HistoryModel(QAbstractTableModel):
    def __init__(self) -> None:
        super().__init__()
        self._headers: list[str] = list(FIXED)
        self._rows: list[tuple[list[str], list[bool]]] = []  # (cells, changed flags per cell)
        self._sequences: list[int] = []  # per row

    def rowCount(self, parent=QModelIndex()) -> int:
        return 0 if parent.isValid() else len(self._rows)

    def columnCount(self, parent=QModelIndex()) -> int:
        return len(self._headers)

    def headerData(self, section, orientation, role=Qt.ItemDataRole.DisplayRole):
        if orientation != Qt.Orientation.Horizontal:
            return None
        if role in (Qt.ItemDataRole.DisplayRole, Qt.ItemDataRole.ToolTipRole):
            return self._headers[section]
        if role == Qt.ItemDataRole.TextAlignmentRole:
            return _align(section)
        return None

    def data(self, index, role=Qt.ItemDataRole.DisplayRole):
        cells, changed = self._rows[index.row()]
        col = index.column()
        if role == Qt.ItemDataRole.DisplayRole:
            return cells[col] if col < len(cells) else ""
        if role == Qt.ItemDataRole.TextAlignmentRole:
            return _align(col)
        if role in (Qt.ItemDataRole.BackgroundRole, Qt.ItemDataRole.ForegroundRole):
            if col < len(changed) and changed[col]:
                bg, fg = state_colors("error")
                return bg if role == Qt.ItemDataRole.BackgroundRole else fg
            if role == Qt.ItemDataRole.ForegroundRole and col in (0, 3, 4):
                return shade(current_theme(), DIM)
        return None

    def sequence(self, row: int) -> int:
        return self._sequences[row]

    def row_of(self, sequence: int) -> int | None:
        try:
            return self._sequences.index(sequence)
        except ValueError:
            return None

    def load(self, history, before=None) -> None:
        """history: [(sequence, FrameInstance)], oldest first; before: the entry just older than it, if any."""
        names: list[str] = []
        units: dict[str, str] = {}
        for _, inst in history:
            for s in inst.signals:
                if s.name not in units:
                    names.append(s.name)
                    units[s.name] = s.unit
        def values_of(inst) -> list[str]:
            by_name = {s.name: format_value_detailed(s) for s in inst.signals}
            return [by_name.get(n, "") for n in names]

        rows = []
        previous_values: list[str] | None = None if before is None else values_of(before[1])
        previous_ts: int | None = None if before is None else before[1].timestamp_ns
        for seq, inst in history:
            values = values_of(inst)
            delta = None if previous_ts is None else inst.timestamp_ns - previous_ts
            cells = [
                f"{seq:,}", format_time(inst.timestamp_ns), format_delta_ms(delta),
                str(inst.source), str(len(inst.raw)), format_raw(inst.raw), *values,
            ]
            if previous_values is None:
                changed = [False] * len(cells)
            else:
                changed = [False] * len(FIXED) + [v != p for v, p in zip(values, previous_values)]
            rows.append((cells, changed))
            previous_values, previous_ts = values, inst.timestamp_ns
        rows.reverse()  # newest on top
        self.beginResetModel()
        self._headers = list(FIXED) + [f"{n} [{units[n]}]" if units[n] else n for n in names]
        self._rows = rows
        self._sequences = [seq for seq, _ in reversed(history)]
        self.endResetModel()


def _align(col: int):
    if col in RIGHT_COLUMNS:
        return Qt.AlignmentFlag.AlignRight | Qt.AlignmentFlag.AlignVCenter
    return Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter


class HistoryWindow(QWidget):
    closed = Signal(int)

    def __init__(self, store: FrameStore, frame_id: int, sender: str | None, parent: QWidget | None = None) -> None:
        super().__init__(parent, Qt.WindowType.Window)
        self.store = store
        self.frame_id = frame_id
        self.sender = sender
        self.setObjectName("historyWindow")
        self.resize(1000, 380)
        self.model = HistoryModel()
        self._columns_fitted = 0

        layout = QVBoxLayout(self)
        layout.setContentsMargins(16, 4, 16, 12)
        layout.setSpacing(6)
        layout.addWidget(section("History"))
        bar = QHBoxLayout()
        bar.setSpacing(12)
        self.title = QLabel()
        self.title.setProperty("role", "readout")
        self.title.setStyleSheet("font-size: 14px;")
        self.meta = QLabel()
        self.meta.setProperty("role", "dim")
        self.freeze = QPushButton("FREEZE")
        self.freeze.setCheckable(True)
        self.freeze.setToolTip("Freeze the view; recording continues")
        self.freeze.toggled.connect(lambda on: None if on else self.refresh())
        bar.addWidget(self.title)
        bar.addWidget(self.meta, 1)
        bar.addWidget(self.freeze)
        layout.addLayout(bar)

        self.view = QTableView()
        self.view.setModel(self.model)
        self._delegate = StateDelegate(self.view)  # only signal columns can be highlighted; the rest paint in C++
        self.view.setSelectionBehavior(QAbstractItemView.SelectionBehavior.SelectRows)
        self.view.setShowGrid(False)
        self.view.setWordWrap(False)
        self.view.setHorizontalScrollMode(QAbstractItemView.ScrollMode.ScrollPerPixel)
        self.view.verticalHeader().hide()
        self.view.verticalHeader().setDefaultSectionSize(20)
        self.view.verticalHeader().setSectionResizeMode(QHeaderView.ResizeMode.Fixed)
        header = self.view.horizontalHeader()
        header.setHighlightSections(False)
        header.setStretchLastSection(True)
        layout.addWidget(self.view, 1)
        layout.addWidget(self._hint())
        self.overlay = CrtOverlay(self)
        self.overlay.set_enabled(current_theme().crt)
        self.refresh()

    @staticmethod
    def _hint() -> QLabel:
        label = QLabel("Newest on top. Reverse video marks a value that changed from the instance below it.")
        label.setProperty("role", "hint")
        return label

    def refresh(self) -> None:
        if self.freeze.isChecked():
            return
        state = self.store.get(self.frame_id)
        name = state.name if state else "—"
        self.setWindowTitle(f"History — {name} {format_id(self.frame_id)}")
        self.title.setText(f"{name}  {format_id(self.frame_id)}")
        count = f"{state.count:,}" if state else "0"
        sender = f"node {self.sender}" if self.sender else "not in the DBC"
        self.meta.setText(f"{sender} · count {count} · depth {self.store.depth}")
        selection = self.view.selectionModel()
        selected = {self.model.sequence(i.row()) for i in selection.selectedRows()}
        current = self.view.currentIndex()
        current = (self.model.sequence(current.row()), current.column()) if current.isValid() else None
        self.model.load(list(state.history) if state else [], state.before_history if state else None)
        if self.model.columnCount() != self._columns_fitted:
            self._fit_columns()
        self._reselect(selected, current)

    def _reselect(self, sequences: set[int], current: tuple[int, int] | None) -> None:
        """The model reset drops the selection; put it back on the same instances, which moved down."""
        selection = QItemSelection()
        last = self.model.columnCount() - 1
        for seq in sequences:
            if (row := self.model.row_of(seq)) is not None:
                selection.select(self.model.index(row, 0), self.model.index(row, last))
        flags = QItemSelectionModel.SelectionFlag.NoUpdate
        if current is not None and (row := self.model.row_of(current[0])) is not None:
            self.view.selectionModel().setCurrentIndex(self.model.index(row, current[1]), flags)
        self.view.selectionModel().select(selection, QItemSelectionModel.SelectionFlag.ClearAndSelect)

    def _fit_columns(self) -> None:
        self._columns_fitted = self.model.columnCount()
        for col in range(len(FIXED), self._columns_fitted):
            self.view.setItemDelegateForColumn(col, self._delegate)
        for col, width in enumerate(FIXED_WIDTHS):
            self.view.setColumnWidth(col, width)
        metrics = self.view.fontMetrics()
        for col in range(len(FIXED), self._columns_fitted):
            text = self.model.headerData(col, Qt.Orientation.Horizontal)
            self.view.setColumnWidth(col, max(90, metrics.horizontalAdvance(text) + 28))

    def showEvent(self, event) -> None:
        super().showEvent(event)
        self.refresh()

    def refresh_theme(self) -> None:
        self.overlay.set_enabled(current_theme().crt)
        self.view.viewport().update()

    def closeEvent(self, event) -> None:
        self.closed.emit(self.frame_id)
        super().closeEvent(event)
