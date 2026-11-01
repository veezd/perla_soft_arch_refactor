"""Per-signal editor for one generator frame: Constant/Random sources, validated through core."""

from __future__ import annotations

from PySide6.QtCore import QAbstractTableModel, QModelIndex, Qt, QTimer, Signal
from PySide6.QtWidgets import QComboBox, QLineEdit, QStyledItemDelegate, QWidget

from canbus_mock.core.dbc import SignalSpec, ValidationError
from canbus_mock.core.generator import LivePlans
from canbus_mock.core.values import Constant, Random, make_constant, make_random
from canbus_mock.gui.theme import state_colors

SIGNAL, UNIT, SOURCE, VALUE, MIN, MAX, ALLOWED = range(7)
COLUMNS = ("SIGNAL", "UNIT", "SOURCE", "VALUE", "MIN", "MAX", "ALLOWED")
SOURCES = ("Constant", "Random")
ERROR_MS = 2500
BLINK_MS = 120


def fmt(v: float) -> str:
    return f"{v:.9g}"


def describe_allowed(spec: SignalSpec) -> str:
    if spec.choices:
        return "named: " + "  ".join(f"{k}={v}" for k, v in spec.choices.items())
    step = f" · step {fmt(spec.resolution)}" if spec.resolution != 1 else ""
    return f"{fmt(spec.allowed_min)} … {fmt(spec.allowed_max)}{step}"


def choice_label(spec: SignalSpec, value: float) -> str:
    raw = round((value - spec.offset) / spec.scale)
    name = spec.choices.get(raw)
    return f"{fmt(value)} {name}" if name else fmt(value)


class SignalEditorModel(QAbstractTableModel):
    rejected = Signal(str, str)  # signal name, reason
    edited = Signal()

    def __init__(self, plans: LivePlans) -> None:
        super().__init__()
        self._plans = plans
        self._frame: str | None = None
        self._errors: dict[tuple[int, int], bool] = {}  # cell -> currently drawn in error state
        self._error_timers: dict[tuple[int, int], QTimer] = {}

    def set_plans(self, plans: LivePlans) -> None:
        self.beginResetModel()
        self._plans = plans
        self.endResetModel()

    def set_frame(self, name: str | None) -> None:
        self.beginResetModel()
        self._frame = name if name in self._plans else None
        self._errors.clear()
        self.endResetModel()

    @property
    def frame(self) -> str | None:
        return self._frame

    def spec(self, row: int) -> SignalSpec:
        return self._plans[self._frame].spec.signals[row]

    def source(self, row: int):
        plan = self._plans[self._frame]
        return plan.sources[plan.spec.signals[row].name]

    def rowCount(self, parent=QModelIndex()) -> int:
        if parent.isValid() or self._frame is None:
            return 0
        return len(self._plans[self._frame].spec.signals)

    def columnCount(self, parent=QModelIndex()) -> int:
        return len(COLUMNS)

    def headerData(self, section, orientation, role=Qt.ItemDataRole.DisplayRole):
        if role == Qt.ItemDataRole.DisplayRole and orientation == Qt.Orientation.Horizontal:
            return COLUMNS[section]
        return None

    def flags(self, index):
        base = Qt.ItemFlag.ItemIsEnabled | Qt.ItemFlag.ItemIsSelectable
        src = self.source(index.row())
        col = index.column()
        if col == SOURCE or (col == VALUE and isinstance(src, Constant)) or (col in (MIN, MAX) and isinstance(src, Random)):
            if not (col in (MIN, MAX) and self.spec(index.row()).choices and False):
                base |= Qt.ItemFlag.ItemIsEditable
        if col in (VALUE, MIN, MAX) and not base & Qt.ItemFlag.ItemIsEditable:
            base &= ~Qt.ItemFlag.ItemIsEnabled
        return base

    def data(self, index, role=Qt.ItemDataRole.DisplayRole):
        row, col = index.row(), index.column()
        spec, src = self.spec(row), self.source(row)
        if role in (Qt.ItemDataRole.BackgroundRole, Qt.ItemDataRole.ForegroundRole):
            if self._errors.get((row, col)):
                colors = state_colors("error")
                return colors[0] if role == Qt.ItemDataRole.BackgroundRole else colors[1]
            return None
        if role == Qt.ItemDataRole.ToolTipRole and col == ALLOWED:
            return describe_allowed(spec)
        if role == Qt.ItemDataRole.EditRole:
            if col == SOURCE:
                return SOURCES[isinstance(src, Random)]
            if col == VALUE and isinstance(src, Constant):
                return fmt(src.value)
            if col == MIN and isinstance(src, Random):
                return fmt(src.lo)
            if col == MAX and isinstance(src, Random):
                return fmt(src.hi)
            return None
        if role != Qt.ItemDataRole.DisplayRole:
            return None
        if col == SIGNAL:
            return spec.name
        if col == UNIT:
            return spec.unit
        if col == SOURCE:
            return "RAND" if isinstance(src, Random) else "CONST"
        if col == VALUE:
            if isinstance(src, Random):
                return "random"
            return choice_label(spec, src.value) if spec.choices else fmt(src.value)
        if col in (MIN, MAX):
            if isinstance(src, Constant):
                return "—"
            v = src.lo if col == MIN else src.hi
            return choice_label(spec, v) if spec.choices else fmt(v)
        return describe_allowed(spec)

    def setData(self, index, value, role=Qt.ItemDataRole.EditRole) -> bool:
        if role != Qt.ItemDataRole.EditRole or self._frame is None:
            return False
        row, col = index.row(), index.column()
        spec, src = self.spec(row), self.source(row)
        text = str(value).strip().split(" ")[0]
        try:
            if col == SOURCE:
                if value == "Random" and isinstance(src, Constant):
                    new = make_random(spec, spec.allowed_min, spec.allowed_max)
                elif value == "Constant" and isinstance(src, Random):
                    new = make_constant(spec, spec.default())
                else:
                    return False
            elif col == VALUE:
                new = make_constant(spec, text)
            elif col == MIN:
                new = make_random(spec, text, src.hi)
            elif col == MAX:
                new = make_random(spec, src.lo, text)
            else:
                return False
        except ValidationError as e:
            self._flash(row, col)
            self.rejected.emit(spec.name, str(e))
            return False
        plan = self._plans[self._frame]
        self._plans.set(self._frame, plan.with_source(spec.name, new))  # live: engine picks it up next send
        self._errors.pop((row, col), None)
        self.dataChanged.emit(self.index(row, 0), self.index(row, len(COLUMNS) - 1))
        self.edited.emit()
        return True

    def _flash(self, row: int, col: int) -> None:
        key = (row, col)
        steps = [True, False, True, False, True]
        for i, on in enumerate(steps):
            QTimer.singleShot(i * BLINK_MS, self, lambda on=on: self._set_error(key, on))
        QTimer.singleShot(ERROR_MS, self, lambda: self._set_error(key, False))

    def _set_error(self, key: tuple[int, int], on: bool) -> None:
        if key[0] >= self.rowCount():
            return
        self._errors[key] = on
        idx = self.index(*key)
        self.dataChanged.emit(idx, idx)


class SignalEditorDelegate(QStyledItemDelegate):
    """Combo editors for SOURCE, enum values and 1-bit signals; a line edit elsewhere."""

    def createEditor(self, parent: QWidget, option, index):
        model: SignalEditorModel = index.model()
        spec = model.spec(index.row())
        col = index.column()
        if col == SOURCE:
            return self._combo(parent, [(s, s) for s in SOURCES])
        if col in (VALUE, MIN, MAX) and spec.choices:
            return self._combo(parent, [(f"{fmt(k * spec.scale + spec.offset)} {v}", fmt(k * spec.scale + spec.offset))
                                        for k, v in spec.choices.items()])
        if col == VALUE and spec.length == 1 and spec.scale == 1 and spec.offset == 0:
            return self._combo(parent, [("0", "0"), ("1", "1")])
        editor = QLineEdit(parent)
        editor.setFrame(False)
        return editor

    def _combo(self, parent: QWidget, items: list[tuple[str, str]]) -> QComboBox:
        combo = QComboBox(parent)
        for label, data in items:
            combo.addItem(label, data)
        combo.activated.connect(lambda _: (self.commitData.emit(combo), self.closeEditor.emit(combo)))
        return combo

    def setEditorData(self, editor, index) -> None:
        current = index.model().data(index, Qt.ItemDataRole.EditRole)
        if isinstance(editor, QComboBox):
            i = editor.findData(current)
            editor.setCurrentIndex(max(i, 0))
            editor.showPopup()
        else:
            editor.setText(current or "")
            editor.selectAll()

    def setModelData(self, editor, model, index) -> None:
        value = editor.currentData() if isinstance(editor, QComboBox) else editor.text()
        model.setData(index, value, Qt.ItemDataRole.EditRole)
