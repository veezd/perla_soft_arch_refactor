"""GENERATOR mode: pick DBC frames, periods and per-signal value sources, then send them."""

from __future__ import annotations

import random
from collections import Counter
from pathlib import Path

from PySide6.QtCore import QAbstractTableModel, QModelIndex, QSettings, Qt, Signal
from PySide6.QtGui import QKeySequence, QShortcut
from PySide6.QtWidgets import (
    QAbstractItemView,
    QButtonGroup,
    QCheckBox,
    QDoubleSpinBox,
    QFileDialog,
    QHBoxLayout,
    QHeaderView,
    QLabel,
    QMessageBox,
    QPushButton,
    QSpinBox,
    QSplitter,
    QTableView,
    QToolButton,
    QVBoxLayout,
    QWidget,
)

from canbus_mock.core.busload import frame_bits, load_percent
from canbus_mock.core.dbc import Dbc, ValidationError
from canbus_mock.core.engine import TxRecord
from canbus_mock.core.frames import Schedule
from canbus_mock.core.generator import GeneratorConfig, LivePlans, Mode, Phase, default_plan, make_schedule
from canbus_mock.core.profiles import dumps_profile, load_profile, loads_profile, save_profile
from canbus_mock.gui.bus_log import format_id
from canbus_mock.gui.mode_view import ModeView, RunState, hint, panel, section
from canbus_mock.gui.theme import state_colors
from canbus_mock.gui.widgets.frame_checklist import ChecklistItem, FrameChecklist
from canbus_mock.gui.widgets.signal_editor import SignalEditorDelegate, SignalEditorModel
from canbus_mock.gui.widgets.state_delegate import StateDelegate

MODES: tuple[Mode, ...] = ("periodic", "sequential", "random")
PHASES: tuple[Phase, ...] = ("spread", "aligned")
MODE_HINTS = {
    "periodic": "Every selected frame is sent on its own period.",
    "sequential": "Frames are sent in list order, one every gap.",
    "random": "A random selected frame is sent every gap.",
}
NUM, ID, FRAME, DLC, CYCLE, PERIOD, SENT, FLAG = range(8)


class SelectedFramesModel(QAbstractTableModel):
    COLUMNS = ("#", "ID", "FRAME", "DLC", "DBC CYCLE", "PERIOD ms", "SENT", "FLAG")
    rejected = Signal(str, str)
    edited = Signal()

    def __init__(self, plans: LivePlans) -> None:
        super().__init__()
        self.plans = plans
        self.order: list[str] = []
        self.sent: Counter[str] = Counter()
        self.periods_editable = True

    def set_order(self, order: list[str]) -> None:
        self.beginResetModel()
        self.order = list(order)
        self.endResetModel()

    def rowCount(self, parent=QModelIndex()) -> int:
        return 0 if parent.isValid() else len(self.order)

    def columnCount(self, parent=QModelIndex()) -> int:
        return len(self.COLUMNS)

    def headerData(self, section, orientation, role=Qt.ItemDataRole.DisplayRole):
        if role == Qt.ItemDataRole.DisplayRole and orientation == Qt.Orientation.Horizontal:
            return self.COLUMNS[section]
        return None

    def flags(self, index):
        flags = Qt.ItemFlag.ItemIsEnabled | Qt.ItemFlag.ItemIsSelectable
        if index.column() == PERIOD and self.periods_editable:
            flags |= Qt.ItemFlag.ItemIsEditable
        return flags

    def data(self, index, role=Qt.ItemDataRole.DisplayRole):
        name = self.order[index.row()]
        plan = self.plans[name]
        spec, col = plan.spec, index.column()
        if role in (Qt.ItemDataRole.BackgroundRole, Qt.ItemDataRole.ForegroundRole) and col == FLAG and plan.faster_than_dbc:
            colors = state_colors("warn")
            return colors[0] if role == Qt.ItemDataRole.BackgroundRole else colors[1]
        if role == Qt.ItemDataRole.EditRole and col == PERIOD:
            return f"{plan.period_s * 1000:g}"
        if role != Qt.ItemDataRole.DisplayRole:
            return None
        if col == FLAG:
            if plan.faster_than_dbc:
                return "[!] faster than DBC"
            return "" if spec.cycle_time_ms else "no DBC cycle"
        return (
            str(index.row() + 1),
            format_id(spec.frame_id, spec.is_extended),
            name,
            str(spec.length),
            f"{spec.cycle_time_ms} ms" if spec.cycle_time_ms else "—",
            f"{plan.period_s * 1000:g}",
            f"{self.sent[name]:,}",
        )[col]

    def setData(self, index, value, role=Qt.ItemDataRole.EditRole) -> bool:
        if index.column() != PERIOD or role != Qt.ItemDataRole.EditRole:
            return False
        name = self.order[index.row()]
        try:
            ms = float(str(value).strip())
            plan = self.plans[name].with_period(ms / 1000)
        except (ValueError, ValidationError) as e:
            self.rejected.emit(f"{name} period", str(e) if isinstance(e, ValidationError) else f"{value!r} is not a number")
            return False
        self.plans.set(name, plan)
        self.dataChanged.emit(self.index(index.row(), 0), self.index(index.row(), FLAG))
        self.edited.emit()
        return True

    def bump_sent(self, counts: Counter[str]) -> None:
        self.sent.update(counts)
        if self.order:
            self.dataChanged.emit(self.index(0, SENT), self.index(len(self.order) - 1, SENT))


class GeneratorView(ModeView):
    def __init__(self, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self.dbc: Dbc | None = None
        self.plans = LivePlans()
        self.order: list[str] = []
        self._run_state: RunState = "stopped"

        root = QHBoxLayout(self)
        root.setContentsMargins(0, 0, 0, 0)
        root.setSpacing(0)
        root.addWidget(self._build_panel())
        root.addWidget(self._build_center(), 1)
        self._sync_mode_controls()

    # ---------------------------------------------------------------- layout

    def _build_panel(self) -> QWidget:
        frame = panel()
        lay = QVBoxLayout(frame)
        lay.setContentsMargins(14, 4, 14, 14)
        lay.setSpacing(6)
        lay.addWidget(section("Frames"))
        self.checklist = FrameChecklist()
        self.checklist.changed.connect(self._on_checked)
        lay.addWidget(self.checklist, 1)

        lay.addWidget(section("Schedule"))
        mrow = QHBoxLayout()
        mrow.setSpacing(0)
        self.mode_group = QButtonGroup(self)
        self.mode_buttons = []
        for i, mode in enumerate(MODES):
            b = QToolButton(text=mode.upper(), checkable=True)
            b.setProperty("role", "segment")
            b.setSizePolicy(b.sizePolicy().horizontalPolicy().Expanding, b.sizePolicy().verticalPolicy())
            self.mode_group.addButton(b, i)
            mrow.addWidget(b, 1)
            self.mode_buttons.append(b)
        self.mode_buttons[0].setChecked(True)
        self.mode_group.idClicked.connect(lambda _: self._sync_mode_controls())
        lay.addLayout(mrow)
        self.mode_hint = hint()
        lay.addWidget(self.mode_hint)

        phrow = QHBoxLayout()
        phrow.setSpacing(0)
        self.phase_label = QLabel("Phase")
        self.phase_label.setFixedWidth(56)
        phrow.addWidget(self.phase_label)
        self.phase_group = QButtonGroup(self)
        self.phase_buttons = []
        tips = {
            "spread": "Frames sharing a period start evenly spaced across it, like independent ECUs",
            "aligned": "Every frame starts at t=0, so frames sharing a period go out as one burst (stress test)",
        }
        for i, phase in enumerate(PHASES):
            b = QToolButton(text=phase.upper(), checkable=True)
            b.setProperty("role", "segment")
            b.setToolTip(tips[phase])
            b.setSizePolicy(b.sizePolicy().horizontalPolicy().Expanding, b.sizePolicy().verticalPolicy())
            self.phase_group.addButton(b, i)
            phrow.addWidget(b, 1)
            self.phase_buttons.append(b)
        self.phase_buttons[0].setChecked(True)
        lay.addLayout(phrow)

        grow = QHBoxLayout()
        grow.setSpacing(8)
        grow.addWidget(QLabel("Gap"))
        self.gap_spin = QDoubleSpinBox()
        self.gap_spin.setRange(0.1, 600_000)
        self.gap_spin.setDecimals(1)
        self.gap_spin.setValue(10)
        self.gap_spin.setSuffix(" ms")
        self.gap_spin.valueChanged.connect(lambda _: self.load_changed.emit())
        grow.addWidget(self.gap_spin, 1)
        self.repeat_check = QCheckBox("Repeat")
        self.repeat_check.setChecked(True)
        self.repeat_check.toggled.connect(lambda _: self._sync_mode_controls())
        grow.addWidget(self.repeat_check)
        lay.addLayout(grow)
        crow = QHBoxLayout()
        crow.setSpacing(8)
        self.count_label = QLabel("Send")
        crow.addWidget(self.count_label)
        self.count_spin = QSpinBox()
        self.count_spin.setRange(1, 10_000_000)
        self.count_spin.setValue(100)
        self.count_spin.setSuffix(" frames")
        crow.addWidget(self.count_spin, 1)
        lay.addLayout(crow)

        lay.addWidget(section("Profile"))
        prow = QHBoxLayout()
        self.save_btn = QPushButton("SAVE…")
        self.save_btn.clicked.connect(self._save_profile)
        self.load_btn = QPushButton("LOAD…")
        self.load_btn.clicked.connect(self._load_profile)
        prow.addWidget(self.save_btn)
        prow.addWidget(self.load_btn)
        lay.addLayout(prow)
        return frame

    def _build_center(self) -> QWidget:
        splitter = QSplitter(Qt.Orientation.Vertical)
        splitter.setChildrenCollapsible(False)

        top = QWidget()
        tl = QVBoxLayout(top)
        tl.setContentsMargins(18, 4, 18, 8)
        tl.setSpacing(6)
        head = QHBoxLayout()
        head.addWidget(section("Selected frames"))
        head.addStretch(1)
        self.up_btn = QPushButton("UP")
        self.down_btn = QPushButton("DOWN")
        self.up_btn.setToolTip("Move the frame earlier in SEQUENTIAL order (Ctrl+Up)")
        self.down_btn.setToolTip("Move the frame later in SEQUENTIAL order (Ctrl+Down)")
        self.up_btn.clicked.connect(lambda: self._move(-1))
        self.down_btn.clicked.connect(lambda: self._move(1))
        head.addWidget(self.up_btn)
        head.addWidget(self.down_btn)
        tl.addLayout(head)
        self.frames_model = SelectedFramesModel(self.plans)
        self.frames_model.rejected.connect(lambda what, why: self.status.emit("error", f"{what}: {why}"))
        self.frames_model.edited.connect(self.load_changed.emit)
        self.frames_table = self._table(self.frames_model, (40, 92, 250, 40, 90, 90, 80))
        self.frames_table.setSelectionMode(QAbstractItemView.SelectionMode.SingleSelection)
        self.frames_table.selectionModel().currentRowChanged.connect(lambda cur, _: self._show_signals(cur.row()))
        self.empty_hint = hint("Tick frames on the left to send them. Double-click PERIOD to change a frame's rate.")
        tl.addWidget(self.frames_table, 1)
        tl.addWidget(self.empty_hint)
        QShortcut(QKeySequence("Ctrl+Up"), self.frames_table, lambda: self._move(-1))
        QShortcut(QKeySequence("Ctrl+Down"), self.frames_table, lambda: self._move(1))
        splitter.addWidget(top)

        bottom = QWidget()
        bl = QVBoxLayout(bottom)
        bl.setContentsMargins(18, 4, 18, 10)
        bl.setSpacing(6)
        self.signals_title = section("Signals")
        bl.addWidget(self.signals_title)
        self.signal_model = SignalEditorModel(self.plans)
        self.signal_model.rejected.connect(lambda sig, why: self.status.emit("error", f"{sig}: {why}"))
        self.signal_table = self._table(self.signal_model, (230, 60, 80, 150, 110, 110))
        self.signal_table.setItemDelegate(SignalEditorDelegate(self.signal_table))
        self.signal_table.setEditTriggers(
            QAbstractItemView.EditTrigger.DoubleClicked
            | QAbstractItemView.EditTrigger.SelectedClicked
            | QAbstractItemView.EditTrigger.EditKeyPressed
        )
        bl.addWidget(self.signal_table, 1)
        bl.addWidget(hint("Double-click a cell to edit. Values outside the DBC range are rejected. Edits apply live."))
        splitter.addWidget(bottom)
        splitter.setSizes([300, 360])
        return splitter

    @staticmethod
    def _table(model: QAbstractTableModel, widths: tuple[int, ...]) -> QTableView:
        t = QTableView()
        t.setModel(model)
        t.setItemDelegate(StateDelegate(t))
        t.setSelectionBehavior(QAbstractItemView.SelectionBehavior.SelectRows)
        t.setShowGrid(False)
        t.setWordWrap(False)
        t.setAlternatingRowColors(True)
        t.verticalHeader().hide()
        t.verticalHeader().setDefaultSectionSize(22)
        header = t.horizontalHeader()
        header.setDefaultAlignment(Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter)
        header.setHighlightSections(False)
        header.setStretchLastSection(True)
        for col, w in enumerate(widths):
            t.setColumnWidth(col, w)
        header.setSectionResizeMode(QHeaderView.ResizeMode.Interactive)
        return t

    # ---------------------------------------------------------------- dbc, selection

    def set_dbc(self, dbc: Dbc) -> None:
        previous = None
        if self.dbc is not None:
            previous = dumps_profile(self._config(), self._edited_plans())
        self.dbc = dbc
        self._reset_plans()
        self.checklist.set_items(
            [ChecklistItem(f.name, format_id(f.frame_id, f.is_extended), None, f.senders[0] if f.senders else "—")
             for f in sorted(dbc.frames, key=lambda f: ((f.senders or ("~",))[0], f.frame_id))]
        )
        if previous:
            self._apply_profile_text(previous, "reloaded DBC")

    def _reset_plans(self) -> None:
        self.plans = LivePlans({f.name: default_plan(f) for f in self.dbc.frames})
        self.frames_model.plans = self.plans
        self.signal_model.set_plans(self.plans)
        self.order = []
        self.frames_model.set_order([])

    def select(self, names: list[str]) -> None:
        self.checklist.set_checked(names)

    def _on_checked(self) -> None:
        checked = self.checklist.checked()
        keep = [n for n in self.order if n in checked]
        self._set_order(keep + [n for n in checked if n not in keep])

    def _set_order(self, order: list[str]) -> None:
        current = self.signal_model.frame
        self.order = order
        self.frames_model.set_order(order)
        self.empty_hint.setVisible(not order)
        row = order.index(current) if current in order else (0 if order else -1)
        if row >= 0:
            self.frames_table.selectRow(row)
        self._show_signals(row)
        self.load_changed.emit()

    def _show_signals(self, row: int) -> None:
        name = self.order[row] if 0 <= row < len(self.order) else None
        self.signal_model.set_frame(name)
        self.signals_title.setText(f"[ SIGNALS · {name.upper()} ]" if name else "[ SIGNALS ]")

    def _move(self, delta: int) -> None:
        if self._run_state != "stopped":
            return
        row = self.frames_table.currentIndex().row()
        target = row + delta
        if not (0 <= row < len(self.order) and 0 <= target < len(self.order)):
            return
        order = list(self.order)
        order[row], order[target] = order[target], order[row]
        self.order = order
        self.frames_model.set_order(order)
        self.frames_table.selectRow(target)

    # ---------------------------------------------------------------- schedule

    def _mode(self) -> Mode:
        return MODES[self.mode_group.checkedId()]

    def _config(self) -> GeneratorConfig:
        return GeneratorConfig(
            mode=self._mode(),
            order=tuple(self.order),
            gap_s=self.gap_spin.value() / 1000,
            repeat=self.repeat_check.isChecked(),
            count=self.count_spin.value(),
            phase=PHASES[self.phase_group.checkedId()],
        )

    def _sync_mode_controls(self) -> None:
        mode = self._mode()
        stopped = self._run_state == "stopped"
        self.mode_hint.setText(MODE_HINTS[mode])
        for b in (*self.phase_buttons, self.phase_label):
            b.setEnabled(stopped and mode == "periodic")
        self.gap_spin.setEnabled(stopped and mode != "periodic")
        self.repeat_check.setEnabled(stopped and mode != "periodic")
        counted = mode == "random" and not self.repeat_check.isChecked()
        self.count_spin.setEnabled(stopped and counted)
        self.count_label.setEnabled(stopped and counted)
        self.up_btn.setEnabled(stopped and mode == "sequential")
        self.down_btn.setEnabled(stopped and mode == "sequential")
        self.frames_model.periods_editable = mode == "periodic"
        self.load_changed.emit()

    def build_schedule(self) -> Schedule | None:
        if self.dbc is None:
            self.status.emit("error", "load a DBC first")
            return None
        if not self.order:
            self.status.emit("warn", "select at least one frame")
            return None
        self.frames_model.sent.clear()
        return make_schedule(self._config(), self.plans, random.Random())

    def set_run_state(self, state: RunState) -> None:
        self._run_state = state
        stopped = state == "stopped"
        self.checklist.set_locked(not stopped)
        for b in self.mode_buttons:
            b.setEnabled(stopped)
        self.load_btn.setEnabled(stopped)
        self._sync_mode_controls()

    def on_records(self, records: list[TxRecord]) -> None:
        self.frames_model.bump_sent(Counter(r.frame.name for r in records))

    def estimated_load(self, bitrate: int) -> float | None:
        if not self.order:
            return None
        frames = []
        for name in self.order:
            spec = self.plans[name].spec
            if self._mode() == "periodic":
                hz = 1 / self.plans[name].period_s
            else:
                hz = 1 / (self.gap_spin.value() / 1000) / len(self.order)
            frames.append((spec.length, spec.is_extended, hz))
        return load_percent(frames, bitrate)

    def refresh_theme(self) -> None:
        self.frames_model.layoutChanged.emit()
        self.signal_model.layoutChanged.emit()

    # ---------------------------------------------------------------- profiles & session

    def _edited_plans(self) -> dict:
        out = {}
        for name, plan in self.plans.items():
            if name in self.order or plan != default_plan(plan.spec):
                out[name] = plan
        return out

    def _save_profile(self) -> None:
        path, _ = QFileDialog.getSaveFileName(self, "Save generator profile", str(Path.home()), "Profiles (*.json)")
        if not path:
            return
        path = Path(path).with_suffix(".json")
        save_profile(path, self._config(), self._edited_plans())
        self.status.emit("info", f"saved profile {path.name}")

    def _load_profile(self) -> None:
        if self.dbc is None:
            return
        path, _ = QFileDialog.getOpenFileName(self, "Load generator profile", str(Path.home()), "Profiles (*.json)")
        if not path:
            return
        try:
            config, plans, errors = load_profile(Path(path), self.dbc)
        except ValueError as e:
            self.status.emit("error", str(e))
            return
        self._apply(config, plans)
        if errors:
            box = QMessageBox(QMessageBox.Icon.Warning, "Profile loaded with problems",
                              f"{len(errors)} entries were skipped:\n\n" + "\n".join(errors), parent=self)
            box.exec()
            self.status.emit("warn", f"loaded {Path(path).name}, {len(errors)} entries skipped")
        else:
            self.status.emit("info", f"loaded profile {Path(path).name}")

    def _apply_profile_text(self, text: str, origin: str) -> None:
        try:
            config, plans, errors = loads_profile(text, self.dbc)
        except ValueError:
            return
        self._apply(config, plans)
        if errors:
            self.status.emit("warn", f"{origin}: {len(errors)} generator entries no longer match the DBC")

    def _apply(self, config: GeneratorConfig, plans: dict) -> None:
        self._reset_plans()
        for name, plan in plans.items():
            self.plans.set(name, plan)
        self.mode_buttons[MODES.index(config.mode)].setChecked(True)
        self.phase_buttons[PHASES.index(config.phase)].setChecked(True)
        self.gap_spin.setValue(config.gap_s * 1000)
        self.repeat_check.setChecked(config.repeat)
        self.count_spin.setValue(config.count)
        self.checklist.blockSignals(True)
        self.checklist.set_checked(config.order)
        self.checklist.blockSignals(False)
        self._set_order(list(config.order))
        self._sync_mode_controls()

    def save_state(self, s: QSettings) -> None:
        if self.dbc is not None:
            s.setValue("generator/state", dumps_profile(self._config(), self._edited_plans()))

    def restore_state(self, s: QSettings) -> None:
        text = s.value("generator/state", "")
        if text and self.dbc is not None:
            self._apply_profile_text(text, "restored session")
