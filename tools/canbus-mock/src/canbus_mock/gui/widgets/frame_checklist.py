"""Searchable frame checklist with ALL / NONE / INVERT, optional grouping and counts."""

from __future__ import annotations

from collections.abc import Iterable
from dataclasses import dataclass

from PySide6.QtCore import Qt, Signal
from PySide6.QtWidgets import (
    QHBoxLayout,
    QHeaderView,
    QLineEdit,
    QPushButton,
    QTreeWidget,
    QTreeWidgetItem,
    QVBoxLayout,
    QWidget,
)

NAME_ROLE = Qt.ItemDataRole.UserRole


@dataclass(frozen=True)
class ChecklistItem:
    name: str
    id_text: str
    count: int | None = None
    group: str | None = None


class FrameChecklist(QWidget):
    changed = Signal()

    def __init__(self, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self._leaves: list[QTreeWidgetItem] = []
        self._locked = False

        layout = QVBoxLayout(self)
        layout.setContentsMargins(0, 0, 0, 0)
        layout.setSpacing(6)
        self._search = QLineEdit()
        self._search.setPlaceholderText("Filter frames…")
        self._search.setClearButtonEnabled(True)
        self._search.textChanged.connect(self._apply_search)
        layout.addWidget(self._search)

        buttons = QHBoxLayout()
        buttons.setSpacing(6)
        self._buttons = []
        for label, fn in (("ALL", lambda: True), ("NONE", lambda: False), ("INVERT", None)):
            b = QPushButton(label)
            b.clicked.connect(lambda _=False, f=fn: self._bulk(f))
            buttons.addWidget(b)
            self._buttons.append(b)
        layout.addLayout(buttons)

        self._tree = QTreeWidget()
        self._tree.setColumnCount(3)
        self._tree.setHeaderLabels(["FRAME", "ID", "#"])
        self._tree.setRootIsDecorated(False)
        self._tree.setUniformRowHeights(True)
        self._tree.setIndentation(14)
        header = self._tree.header()
        header.setStretchLastSection(False)
        header.setDefaultAlignment(Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter)
        header.setSectionResizeMode(0, QHeaderView.ResizeMode.Stretch)
        header.setSectionResizeMode(1, QHeaderView.ResizeMode.ResizeToContents)
        header.setSectionResizeMode(2, QHeaderView.ResizeMode.ResizeToContents)
        self._tree.itemChanged.connect(self._on_item_changed)
        layout.addWidget(self._tree, 1)

    def set_items(self, items: Iterable[ChecklistItem], checked: Iterable[str] = ()) -> None:
        checked = set(checked)
        self._tree.blockSignals(True)
        self._tree.clear()
        self._leaves = []
        groups: dict[str, QTreeWidgetItem] = {}
        items = list(items)
        grouped = any(i.group for i in items)
        self._tree.setRootIsDecorated(grouped)
        self._tree.setColumnHidden(2, not any(i.count is not None for i in items))
        for it in items:
            parent = self._tree.invisibleRootItem()
            if grouped:
                key = it.group or "—"
                if key not in groups:
                    g = QTreeWidgetItem([key, "", ""])
                    g.setFlags(g.flags() | Qt.ItemFlag.ItemIsAutoTristate | Qt.ItemFlag.ItemIsUserCheckable)
                    g.setCheckState(0, Qt.CheckState.Unchecked)
                    self._tree.addTopLevelItem(g)
                    g.setExpanded(True)
                    groups[key] = g
                parent = groups[key]
            leaf = QTreeWidgetItem([it.name, it.id_text, "" if it.count is None else str(it.count)])
            leaf.setData(0, NAME_ROLE, it.name)
            leaf.setFlags(leaf.flags() | Qt.ItemFlag.ItemIsUserCheckable)
            leaf.setCheckState(0, Qt.CheckState.Checked if it.name in checked else Qt.CheckState.Unchecked)
            leaf.setTextAlignment(2, Qt.AlignmentFlag.AlignRight | Qt.AlignmentFlag.AlignVCenter)
            parent.addChild(leaf)
            self._leaves.append(leaf)
        self._tree.blockSignals(False)
        self._apply_search(self._search.text())
        self._apply_lock()

    def checked(self) -> list[str]:
        return [leaf.data(0, NAME_ROLE) for leaf in self._leaves if leaf.checkState(0) == Qt.CheckState.Checked]

    def names(self) -> list[str]:
        return [leaf.data(0, NAME_ROLE) for leaf in self._leaves]

    def set_checked(self, names: Iterable[str]) -> None:
        names = set(names)
        self._tree.blockSignals(True)
        for leaf in self._leaves:
            leaf.setCheckState(0, Qt.CheckState.Checked if leaf.data(0, NAME_ROLE) in names else Qt.CheckState.Unchecked)
        self._tree.blockSignals(False)
        self._tree.viewport().update()
        self.changed.emit()

    def set_locked(self, locked: bool) -> None:
        self._locked = locked
        self._apply_lock()

    def current_name(self) -> str | None:
        item = self._tree.currentItem()
        return item.data(0, NAME_ROLE) if item else None

    @property
    def tree(self) -> QTreeWidget:
        return self._tree

    def _apply_lock(self) -> None:
        for b in self._buttons:
            b.setEnabled(not self._locked)
        self._tree.blockSignals(True)
        for item in self._all_items():
            flags = item.flags()
            if self._locked:
                flags &= ~Qt.ItemFlag.ItemIsUserCheckable
            else:
                flags |= Qt.ItemFlag.ItemIsUserCheckable
            item.setFlags(flags)
        self._tree.blockSignals(False)

    def _all_items(self) -> list[QTreeWidgetItem]:
        out = []
        for i in range(self._tree.topLevelItemCount()):
            top = self._tree.topLevelItem(i)
            out.append(top)
            out.extend(top.child(j) for j in range(top.childCount()))
        return out

    def _bulk(self, fn) -> None:
        self._tree.blockSignals(True)
        for leaf in self._leaves:
            if leaf.isHidden():
                continue
            on = (leaf.checkState(0) != Qt.CheckState.Checked) if fn is None else fn()
            leaf.setCheckState(0, Qt.CheckState.Checked if on else Qt.CheckState.Unchecked)
        self._tree.blockSignals(False)
        self._tree.viewport().update()
        self.changed.emit()

    def _apply_search(self, text: str) -> None:
        needle = text.strip().lower()
        for leaf in self._leaves:
            leaf.setHidden(bool(needle) and needle not in leaf.text(0).lower() and needle not in leaf.text(1).lower())
        for i in range(self._tree.topLevelItemCount()):
            top = self._tree.topLevelItem(i)
            if top.childCount():
                top.setHidden(all(top.child(j).isHidden() for j in range(top.childCount())))

    def _on_item_changed(self, item: QTreeWidgetItem, column: int) -> None:
        if column == 0:
            self.changed.emit()
