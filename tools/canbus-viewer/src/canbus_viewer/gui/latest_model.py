"""LATEST: a two-level item model (frames → signals) over FrameStore, filtered and sorted in place.

Index internal ids: 0 for a frame row, frame_id + 1 for its signal rows. Child indexes therefore
stay valid when frames are re-sorted; only top-level persistent indexes need remapping.

Value updates emit one dataChanged per tick spanning every frame row; QTreeView answers a
multi-cell range by repainting its viewport, which also refreshes the visible signal rows.
Per-frame child dataChanged signals cost ~50 ms per tick at 4 kHz (Qt calls back into
index()/parent() for each) and are not needed for that repaint.
"""

from __future__ import annotations

from enum import IntEnum

from PySide6.QtCore import QAbstractItemModel, QModelIndex, Qt
from PySide6.QtGui import QFont

from canbus_viewer.core.filtering import FrameFilter
from canbus_viewer.core.formatting import (
    format_age,
    format_id,
    format_rate,
    format_value,
)
from canbus_viewer.core.frames import Signal
from canbus_viewer.core.store import FrameStore, IngestResult
from canbus_viewer.gui.theme import DIM, current_theme, shade


class Col(IntEnum):
    NAME = 0
    ID = 1
    VALUE = 2
    UNIT = 3
    COUNT = 4
    RATE = 5
    AGE = 6


HEADERS = tuple(c.name for c in Col)
LIVE_COLUMNS = (Col.COUNT, Col.RATE, Col.AGE)
RIGHT = Qt.AlignmentFlag.AlignRight | Qt.AlignmentFlag.AlignVCenter
LEFT = Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter
FRAME_ID_ROLE = Qt.ItemDataRole.UserRole
_ROLES = frozenset({
    Qt.ItemDataRole.DisplayRole, Qt.ItemDataRole.TextAlignmentRole, Qt.ItemDataRole.ForegroundRole,
    Qt.ItemDataRole.FontRole, Qt.ItemDataRole.ToolTipRole, FRAME_ID_ROLE,
})


_FONT: QFont | None = None


def _frame_font() -> QFont:
    global _FONT
    if _FONT is None:
        from PySide6.QtWidgets import QApplication

        _FONT = QFont(QApplication.font())
        _FONT.setWeight(QFont.Weight.Medium)
    return _FONT


class LatestModel(QAbstractItemModel):
    def __init__(self, store: FrameStore, senders: dict[int, str] | None = None) -> None:
        super().__init__()
        self.store = store
        self.senders = senders or {}
        self.filter = FrameFilter()
        self._rows: list[int] = []  # visible frame ids in display order
        self._row_of: dict[int, int] = {}
        self._children: dict[int, tuple[Signal, ...]] = {}  # visible signals per visible frame
        self._forced: set[int] = set()  # frames the filter shows expanded (matched by signal name)
        self._sort: tuple[int, Qt.SortOrder] = (-1, Qt.SortOrder.AscendingOrder)
        self._arrival: dict[int, int] = {}
        self._live: dict[int, tuple[str, str, str]] = {}  # COUNT, RATE, AGE text, formatted once per tick
        self._dim = shade(current_theme(), DIM)

    # ---------------------------------------------------------------- Qt model API

    def index(self, row, column, parent=QModelIndex()):
        if row < 0 or not 0 <= column < len(Col):
            return QModelIndex()
        if not parent.isValid():
            return self.createIndex(row, column, 0) if row < len(self._rows) else QModelIndex()
        if parent.internalId() != 0 or parent.row() >= len(self._rows):
            return QModelIndex()
        fid = self._rows[parent.row()]
        return self.createIndex(row, column, fid + 1) if row < len(self._children.get(fid, ())) else QModelIndex()

    def parent(self, index):
        if not index.isValid() or index.internalId() == 0:
            return QModelIndex()
        row = self._row_of.get(index.internalId() - 1)
        return QModelIndex() if row is None else self.createIndex(row, 0, 0)

    def rowCount(self, parent=QModelIndex()) -> int:
        if not parent.isValid():
            return len(self._rows)
        if parent.internalId() != 0 or parent.column() != 0:
            return 0
        return len(self._children.get(self._rows[parent.row()], ()))

    def columnCount(self, parent=QModelIndex()) -> int:
        return len(Col)

    def headerData(self, section, orientation, role=Qt.ItemDataRole.DisplayRole):
        if orientation != Qt.Orientation.Horizontal:
            return None
        if role == Qt.ItemDataRole.DisplayRole:
            return HEADERS[section]
        if role == Qt.ItemDataRole.TextAlignmentRole:
            return RIGHT if section in LIVE_COLUMNS else LEFT
        return None

    def data(self, index, role=Qt.ItemDataRole.DisplayRole):
        if role not in _ROLES or not index.isValid():  # painting asks ~10 roles per cell; answer most in C++
            return None
        col = index.column()
        if index.internalId() == 0:
            return self._frame_data(self._rows[index.row()], col, role)
        fid = index.internalId() - 1
        children = self._children.get(fid, ())
        if index.row() >= len(children):
            return None
        return self._signal_data(children[index.row()], col, role)

    def _frame_data(self, fid: int, col: int, role):
        if role == FRAME_ID_ROLE:
            return fid
        state = self.store.get(fid)
        if role == Qt.ItemDataRole.DisplayRole:
            if col == Col.NAME:
                return state.name
            if col == Col.ID:
                return format_id(fid)
            if col in LIVE_COLUMNS:
                live = self._live.get(fid) or self._format_live(fid)
                return live[col - Col.COUNT]
            return None
        if role == Qt.ItemDataRole.TextAlignmentRole:
            return RIGHT if col in LIVE_COLUMNS else LEFT
        if role == Qt.ItemDataRole.ForegroundRole and col == Col.ID:
            return self._dim
        if role == Qt.ItemDataRole.FontRole and col == Col.NAME:
            return _frame_font()
        if role == Qt.ItemDataRole.ToolTipRole and col == Col.NAME:
            sender = self.senders.get(fid)
            return f"{state.name}\nsender {sender}" if sender else f"{state.name}\nnot in the DBC"
        return None

    def _signal_data(self, sig: Signal, col: int, role):
        if role == Qt.ItemDataRole.DisplayRole:
            if col == Col.NAME:
                return sig.name
            if col == Col.VALUE:
                return format_value(sig)
            if col == Col.UNIT:
                return sig.unit
            return None
        if role == Qt.ItemDataRole.ForegroundRole and col in (Col.NAME, Col.UNIT):
            return self._dim
        if role == Qt.ItemDataRole.ToolTipRole and col == Col.VALUE and sig.label:
            return f"{sig.label} ({sig.value:g})"
        return None

    def _format_live(self, fid: int) -> tuple[str, str, str]:
        live = (
            f"{self.store.get(fid).count:,}",
            format_rate(self.store.rate(fid)),
            format_age(self.store.age_ns(fid)),
        )
        self._live[fid] = live
        return live

    def refresh_theme(self) -> None:
        self._dim = shade(current_theme(), DIM)

    def sort(self, column: int, order=Qt.SortOrder.AscendingOrder) -> None:
        self._sort = (column, order)
        self._reorder()

    # ---------------------------------------------------------------- public API

    @property
    def sort_state(self) -> tuple[int, Qt.SortOrder]:
        return self._sort

    def frame_id(self, index: QModelIndex) -> int | None:
        if not index.isValid() or index.internalId() != 0:
            return None
        return self._rows[index.row()]

    def frame_index(self, fid: int) -> QModelIndex:
        row = self._row_of.get(fid)
        return QModelIndex() if row is None else self.createIndex(row, 0, 0)

    def visible_ids(self) -> list[int]:
        return list(self._rows)

    def forced_expanded(self) -> set[int]:
        return set(self._forced)

    def set_filter(self, frame_filter: FrameFilter) -> None:
        self.filter = frame_filter
        self.rebuild()

    def rebuild(self) -> None:
        """Recompute rows and children from scratch (filter change, CLEAR, DBC change)."""
        self.beginResetModel()
        self._live.clear()
        self._arrival = {fid: i for i, fid in enumerate(self.store.order)}
        self._rows, self._children, self._forced = [], {}, set()
        for fid in self.store.order:
            self._admit(fid)
        self._rows.sort(key=self._sort_key(), reverse=self._reverse())
        self._index_rows()
        self.endResetModel()

    def refresh(self, result: IngestResult | None) -> None:
        """10 Hz tick: append new frames, update changed values, repaint live columns."""
        if result is not None and self._signal_match_flipped(result):
            self.rebuild()
            return
        if result is not None:
            for fid in result.new_ids:
                self._arrival[fid] = len(self._arrival)
                if self._passes(fid) is None:
                    continue
                row = len(self._rows)
                self.beginInsertRows(QModelIndex(), row, row)
                self._admit(fid)
                self._index_rows()
                self.endInsertRows()
            for fid in result.changed_ids:
                if fid in self._row_of and fid not in result.new_ids:
                    self._update_children(fid)
        self._live.clear()
        if self._rows:
            last = len(self._rows) - 1
            self.dataChanged.emit(self.index(0, 0), self.index(last, len(Col) - 1), [Qt.ItemDataRole.DisplayRole])
        if (result is not None and result.new_ids and self._sort[0] >= 0) or self._sort[0] in LIVE_COLUMNS:
            self._reorder()

    # ---------------------------------------------------------------- internals

    def _signal_match_flipped(self, result: IngestResult) -> bool:
        """A filter matching signal names shows or hides a frame whose signal set changed (multiplexing)."""
        if not self.filter.active:
            return False
        new = set(result.new_ids)
        return any((self._passes(fid) is None) == (fid in self._row_of) for fid in result.changed_ids - new)

    def _passes(self, fid: int):
        state = self.store.get(fid)
        return self.filter.match(fid, state.name, [s.name for s in state.latest.signals])

    def _admit(self, fid: int) -> None:
        match = self._passes(fid)
        if match is None:
            return
        self._rows.append(fid)
        self._children[fid] = self._visible_signals(fid, match.signals)
        if match.expand:
            self._forced.add(fid)

    def _visible_signals(self, fid: int, names: tuple[str, ...] | None) -> tuple[Signal, ...]:
        signals = self.store.get(fid).latest.signals
        return signals if names is None else tuple(s for s in signals if s.name in names)

    def _update_children(self, fid: int) -> None:
        match = self._passes(fid)
        new = self._visible_signals(fid, None if match is None else match.signals)
        old = self._children[fid]
        parent = self.frame_index(fid)
        if [s.name for s in old] != [s.name for s in new]:
            if old:
                self.beginRemoveRows(parent, 0, len(old) - 1)
                self._children[fid] = ()
                self.endRemoveRows()
            if new:
                self.beginInsertRows(parent, 0, len(new) - 1)
                self._children[fid] = new
                self.endInsertRows()
            return
        self._children[fid] = new  # values repaint with refresh()'s frame-wide dataChanged

    def _index_rows(self) -> None:
        self._row_of = {fid: i for i, fid in enumerate(self._rows)}

    def _reverse(self) -> bool:
        return self._sort[0] >= 0 and self._sort[1] == Qt.SortOrder.DescendingOrder

    def _sort_key(self):
        column = self._sort[0]
        arrival = self._arrival
        store = self.store
        if column == Col.NAME:
            return lambda fid: (store.get(fid).name.lower(), arrival.get(fid, 0))
        if column == Col.ID:
            return lambda fid: fid
        if column == Col.COUNT:
            return lambda fid: (store.get(fid).count, arrival.get(fid, 0))
        if column == Col.RATE:
            return lambda fid: (store.rate(fid) or -1.0, arrival.get(fid, 0))
        if column == Col.AGE:
            return lambda fid: (store.age_ns(fid) or 0, arrival.get(fid, 0))
        return lambda fid: arrival.get(fid, 0)  # unsorted, VALUE, UNIT: first-arrival order

    def _reorder(self) -> None:
        new_rows = sorted(self._rows, key=self._sort_key(), reverse=self._reverse())
        if new_rows == self._rows:
            return
        self.layoutAboutToBeChanged.emit()
        old_persistent = [p for p in self.persistentIndexList() if p.isValid() and p.internalId() == 0]
        old_ids = [(self._rows[p.row()], p.column()) for p in old_persistent]
        self._rows = new_rows
        self._index_rows()
        new_persistent = [self.createIndex(self._row_of[fid], col, 0) for fid, col in old_ids]
        self.changePersistentIndexList(old_persistent, new_persistent)
        self.layoutChanged.emit()

