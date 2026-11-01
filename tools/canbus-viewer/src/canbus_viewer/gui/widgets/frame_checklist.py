"""Frame checklist grouped by sender node, with ALL / NONE / INVERT, external search and dimmed unseen frames.

Adapted from canbus-mock's FrameChecklist; items are keyed by frame ID instead of name.
"""

from __future__ import annotations

from collections.abc import Callable, Iterable
from dataclasses import dataclass

from PySide6.QtCore import Qt, Signal
from PySide6.QtGui import QBrush
from PySide6.QtWidgets import (
    QHBoxLayout,
    QHeaderView,
    QPushButton,
    QTreeWidget,
    QTreeWidgetItem,
    QVBoxLayout,
    QWidget,
)

from canbus_viewer.gui.theme import DISABLED, TEXT, current_theme, shade

ID_ROLE = Qt.ItemDataRole.UserRole


@dataclass(frozen=True)
class ChecklistItem:
    frame_id: int
    name: str
    id_text: str
    group: str


class FrameChecklist(QWidget):
    changed = Signal()

    def __init__(self, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self._leaves: dict[int, QTreeWidgetItem] = {}
        self._groups: dict[str, QTreeWidgetItem] = {}
        self._seen: set[int] = set()
        self._hidden_absent: set[int] = set()  # unticked IDs with no item yet (not in DBC, not received)
        self._visible: Callable[[int, str], bool] = lambda _id, _name: True

        layout = QVBoxLayout(self)
        layout.setContentsMargins(0, 0, 0, 0)
        layout.setSpacing(6)
        buttons = QHBoxLayout()
        buttons.setSpacing(6)
        for label, fn in (("ALL", lambda _on: True), ("NONE", lambda _on: False), ("INVERT", lambda on: not on)):
            b = QPushButton(label)
            b.clicked.connect(lambda _=False, f=fn: self._bulk(f))
            buttons.addWidget(b)
        layout.addLayout(buttons)

        self._tree = QTreeWidget()
        self._tree.setColumnCount(2)
        self._tree.setHeaderLabels(["FRAME", "ID"])
        self._tree.setUniformRowHeights(True)
        self._tree.setIndentation(14)
        header = self._tree.header()
        header.setStretchLastSection(False)
        header.setDefaultAlignment(Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter)
        header.setSectionResizeMode(0, QHeaderView.ResizeMode.Stretch)
        header.setSectionResizeMode(1, QHeaderView.ResizeMode.ResizeToContents)
        self._tree.itemChanged.connect(self._on_item_changed)
        layout.addWidget(self._tree, 1)

    @property
    def tree(self) -> QTreeWidget:
        return self._tree

    def set_items(self, items: Iterable[ChecklistItem], hidden: Iterable[int] = ()) -> None:
        hidden = set(hidden)
        items = list(items)
        self._hidden_absent = hidden - {it.frame_id for it in items}
        self._tree.blockSignals(True)
        self._tree.clear()
        self._leaves.clear()
        self._groups.clear()
        for it in items:
            self._add(it, it.frame_id not in hidden)
        self._tree.blockSignals(False)
        self._restyle()
        self.apply_search(self._visible)

    def add_item(self, item: ChecklistItem) -> None:
        """Add a frame that was received but is not in the DBC (ticked unless it was unticked before)."""
        if item.frame_id in self._leaves:
            return
        self._tree.blockSignals(True)
        self._add(item, item.frame_id not in self._hidden_absent)
        self._hidden_absent.discard(item.frame_id)
        self._tree.blockSignals(False)
        self._restyle([item.frame_id])
        self.apply_search(self._visible)

    def hidden(self) -> set[int]:
        unticked = {fid for fid, leaf in self._leaves.items() if leaf.checkState(0) != Qt.CheckState.Checked}
        return unticked | self._hidden_absent

    def set_seen(self, ids: Iterable[int]) -> None:
        ids = [i for i in ids if i not in self._seen]
        if ids:
            self._seen.update(ids)
            self._restyle(ids)

    def clear_seen(self) -> None:
        self._seen.clear()
        self._restyle()

    def apply_search(self, visible: Callable[[int, str], bool]) -> None:
        self._visible = visible
        for fid, leaf in self._leaves.items():
            leaf.setHidden(not visible(fid, leaf.text(0)))
        for group in self._groups.values():
            group.setHidden(all(group.child(j).isHidden() for j in range(group.childCount())))

    def refresh_theme(self) -> None:
        self._restyle()

    # ---------------------------------------------------------------- internals

    def _add(self, it: ChecklistItem, checked: bool) -> None:
        group = self._groups.get(it.group)
        if group is None:
            group = QTreeWidgetItem([it.group, ""])
            group.setFlags(group.flags() | Qt.ItemFlag.ItemIsAutoTristate | Qt.ItemFlag.ItemIsUserCheckable)
            group.setCheckState(0, Qt.CheckState.Unchecked)
            self._tree.addTopLevelItem(group)
            group.setExpanded(True)
            self._groups[it.group] = group
        leaf = QTreeWidgetItem([it.name, it.id_text])
        leaf.setData(0, ID_ROLE, it.frame_id)
        leaf.setToolTip(0, it.name)
        leaf.setFlags(leaf.flags() | Qt.ItemFlag.ItemIsUserCheckable)
        leaf.setCheckState(0, Qt.CheckState.Checked if checked else Qt.CheckState.Unchecked)
        group.addChild(leaf)
        self._leaves[it.frame_id] = leaf

    def _restyle(self, ids: Iterable[int] | None = None) -> None:
        theme = current_theme()
        seen, unseen = QBrush(shade(theme, TEXT)), QBrush(shade(theme, DISABLED))
        self._tree.blockSignals(True)
        for fid in self._leaves if ids is None else ids:
            leaf = self._leaves.get(fid)
            if leaf is None:
                continue
            brush = seen if fid in self._seen else unseen
            leaf.setForeground(0, brush)
            leaf.setForeground(1, brush)
            leaf.setToolTip(1, "" if fid in self._seen else "not received yet")
        self._tree.blockSignals(False)

    def _bulk(self, fn: Callable[[bool], bool]) -> None:
        self._tree.blockSignals(True)
        for leaf in self._leaves.values():
            if leaf.isHidden():
                continue
            on = fn(leaf.checkState(0) == Qt.CheckState.Checked)
            leaf.setCheckState(0, Qt.CheckState.Checked if on else Qt.CheckState.Unchecked)
        self._tree.blockSignals(False)
        self._tree.viewport().update()
        self.changed.emit()

    def _on_item_changed(self, item: QTreeWidgetItem, column: int) -> None:
        if column == 0:
            self.changed.emit()
