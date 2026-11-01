"""REPLAY mode: load a recording, filter it, play it back with the recorded timing."""

from __future__ import annotations

import json
import re
from datetime import datetime, timedelta, timezone
from pathlib import Path

from PySide6.QtCore import QAbstractTableModel, QModelIndex, QObject, QRunnable, QSettings, Qt, QThreadPool, QTimer, Signal
from PySide6.QtGui import QStandardItem, QStandardItemModel
from PySide6.QtWidgets import (
    QAbstractItemView,
    QCheckBox,
    QComboBox,
    QDialog,
    QDialogButtonBox,
    QFileDialog,
    QGridLayout,
    QHBoxLayout,
    QHeaderView,
    QLabel,
    QLineEdit,
    QPushButton,
    QSlider,
    QSpinBox,
    QTableView,
    QVBoxLayout,
    QWidget,
)

from canbus_mock.core.busload import frame_bits
from canbus_mock.core.dbc import Dbc
from canbus_mock.core.engine import TxRecord
from canbus_mock.core.recording import LoadReport, Recording, RecordingError, load_recording
from canbus_mock.core.replay import ReplayFilter, ReplaySchedule
from canbus_mock.gui.bus_log import format_data, format_id, format_values
from canbus_mock.gui.crt import CrtOverlay
from canbus_mock.gui.mode_view import ModeView, RunState, hint, panel, section
from canbus_mock.gui.theme import blink, current_theme, glow, set_state
from canbus_mock.gui.widgets.frame_checklist import ChecklistItem, FrameChecklist
from canbus_mock.gui.widgets.range_slider import RangeSlider

SPEEDS = (0.25, 0.5, 1.0, 2.0, 5.0, 10.0)
READOUT_MS = 100  # position readout refresh while running; the table only moves when not running
MS = 1_000_000
_CLOCK_RE = re.compile(r"^\s*(?:(\d{4}-\d{2}-\d{2})[ T])?(\d{1,2}):(\d{2})(?::(\d{2})(?:\.(\d{1,9}))?)?\s*$")


def local_dt(t_ns: int, offset: timedelta) -> datetime:
    return datetime.fromtimestamp(t_ns // 1_000_000_000, timezone(offset)).replace(
        microsecond=(t_ns % 1_000_000_000) // 1000
    )


def fmt_clock(t_ns: int, offset: timedelta, with_date: bool = False, digits: int = 3) -> str:
    dt = local_dt(t_ns, offset)
    frac = f"{(t_ns % 1_000_000_000):09d}"[:digits]
    return f"{dt:%Y-%m-%d }" * with_date + f"{dt:%H:%M:%S}.{frac}"


def parse_clock(text: str, rec: Recording) -> int | None:
    """HH:MM[:SS[.fff]] (optionally prefixed by YYYY-MM-DD) in the recording's local time → UTC ns."""
    m = _CLOCK_RE.match(text)
    if not m:
        return None
    date_s, hh, mm, ss, frac = m.groups()
    tz = timezone(rec.utc_offset)
    day = datetime.strptime(date_s, "%Y-%m-%d").date() if date_s else local_dt(rec.start_ns, rec.utc_offset).date()
    try:
        dt = datetime(day.year, day.month, day.day, int(hh), int(mm), int(ss or 0), tzinfo=tz)
    except ValueError:
        return None
    ns = int(dt.timestamp()) * 1_000_000_000 + int((frac or "0").ljust(9, "0")[:9])
    if not date_s and ns < rec.start_ns - 1_000_000_000 and rec.end_ns - rec.start_ns > 0:
        ns += 86_400 * 1_000_000_000  # time-of-day after midnight in a multi-day recording
    return ns


class InstanceModel(QAbstractTableModel):
    COLUMNS = ("#", "TIME", "ID", "FRAME", "DLC", "DATA", "SIGNALS")

    def __init__(self) -> None:
        super().__init__()
        self._schedule: ReplaySchedule | None = None
        self._offset = timedelta(0)

    def set_schedule(self, schedule: ReplaySchedule | None, offset: timedelta) -> None:
        self.beginResetModel()
        self._schedule, self._offset = schedule, offset
        self.endResetModel()

    def rowCount(self, parent=QModelIndex()) -> int:
        return 0 if parent.isValid() or self._schedule is None else self._schedule.total

    def columnCount(self, parent=QModelIndex()) -> int:
        return len(self.COLUMNS)

    def headerData(self, section, orientation, role=Qt.ItemDataRole.DisplayRole):
        if role == Qt.ItemDataRole.DisplayRole and orientation == Qt.Orientation.Horizontal:
            return self.COLUMNS[section]
        return None

    def data(self, index, role=Qt.ItemDataRole.DisplayRole):
        if role != Qt.ItemDataRole.DisplayRole:
            return None
        inst = self._schedule.instance(index.row())
        f = inst.frame
        return (
            str(index.row() + 1),
            fmt_clock(inst.t_ns, self._offset, digits=6),
            format_id(f.arbitration_id, f.is_extended),
            f.name,
            str(len(f.data)),
            format_data(f.data),
            format_values(f.values),
        )[index.column()]


class _LoadSignals(QObject):
    done = Signal(object, object, str)


class _LoadTask(QRunnable):
    def __init__(self, path: Path, dbc: Dbc, signals: _LoadSignals) -> None:
        super().__init__()
        self.path, self.dbc, self.signals = path, dbc, signals

    def run(self) -> None:
        try:
            rec, report = load_recording(self.path, self.dbc)
        except RecordingError as e:
            self.signals.done.emit(None, None, str(e))
        else:
            self.signals.done.emit(rec, report, "")


class ReportDialog(QDialog):
    def __init__(self, report: LoadReport, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self.setWindowTitle("Load report")
        self.resize(820, 520)
        layout = QVBoxLayout(self)
        layout.setContentsMargins(16, 8, 16, 16)
        layout.addWidget(section("Load report"))
        counts = report.counts()
        summary = ", ".join(f"{n} {reason}" for reason, n in counts.items())
        layout.addWidget(hint(f"{report.skipped_instances} instances skipped. {summary}."))
        model = QStandardItemModel(0, 5, self)
        model.setHorizontalHeaderLabels(["ROW", "LEVEL", "FRAME", "SIGNAL", "REASON"])
        for e in report.entries:
            model.appendRow([QStandardItem("" if e.row is None else str(e.row)), QStandardItem(e.level.upper()),
                             QStandardItem(e.frame), QStandardItem(e.signal), QStandardItem(e.reason)])
        view = QTableView()
        view.setModel(model)
        view.verticalHeader().hide()
        view.verticalHeader().setDefaultSectionSize(20)
        view.setShowGrid(False)
        view.setEditTriggers(QAbstractItemView.EditTrigger.NoEditTriggers)
        view.horizontalHeader().setDefaultAlignment(Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter)
        view.horizontalHeader().setStretchLastSection(True)
        view.setColumnWidth(2, 260)
        view.setColumnWidth(3, 200)
        layout.addWidget(view, 1)
        buttons = QDialogButtonBox(QDialogButtonBox.StandardButton.Close)
        buttons.rejected.connect(self.reject)
        layout.addWidget(buttons)
        CrtOverlay(self).set_enabled(current_theme().crt)


class FramesDialog(QDialog):
    """Pick which recorded frames REPLAY sends. OK applies, CANCEL discards."""

    def __init__(self, items: list[ChecklistItem], checked: list[str], parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self.setWindowTitle("Frames")
        self.resize(560, 640)
        layout = QVBoxLayout(self)
        layout.setContentsMargins(16, 8, 16, 16)
        layout.setSpacing(6)
        layout.addWidget(section("Frames"))
        layout.addWidget(hint("Only ticked frames are replayed. # is the number of instances in the recording."))
        self.checklist = FrameChecklist()
        self.checklist.set_items(items, checked=checked)
        self.checklist.changed.connect(self._update_count)
        layout.addWidget(self.checklist, 1)
        self.count = hint()
        layout.addWidget(self.count)
        buttons = QDialogButtonBox(QDialogButtonBox.StandardButton.Ok | QDialogButtonBox.StandardButton.Cancel)
        buttons.accepted.connect(self.accept)
        buttons.rejected.connect(self.reject)
        layout.addWidget(buttons)
        self._update_count()
        CrtOverlay(self).set_enabled(current_theme().crt)

    def _update_count(self) -> None:
        self.count.setText(f"{len(self.checklist.checked())} of {len(self.checklist.names())} frames selected")

    def checked(self) -> list[str]:
        return self.checklist.checked()


class ReplayView(ModeView):
    supports_pause = True

    def __init__(self, parent: QWidget | None = None) -> None:
        super().__init__(parent)
        self.dbc: Dbc | None = None
        self.recording: Recording | None = None
        self.report: LoadReport | None = None
        self.schedule: ReplaySchedule | None = None
        self._path: Path | None = None
        self._pending_state: dict | None = None
        self._run_state: RunState = "stopped"
        self._bits_per_s: float | None = None
        self._window = (0, 0)  # filter bounds, UTC ns
        self._frame_items: list[ChecklistItem] = []
        self._frames_checked: list[str] = []
        self._latest_index: int | None = None
        self._readout_timer = QTimer(self, interval=READOUT_MS, timeout=self._refresh_readout)
        self._signals = _LoadSignals(self)
        self._signals.done.connect(self._on_loaded)

        root = QHBoxLayout(self)
        root.setContentsMargins(0, 0, 0, 0)
        root.setSpacing(0)
        root.addWidget(self._build_panel())
        root.addWidget(self._build_center(), 1)
        self._sync_enabled()

    # ---------------------------------------------------------------- layout

    def _build_panel(self) -> QWidget:
        frame = panel()
        lay = QVBoxLayout(frame)
        lay.setContentsMargins(14, 4, 14, 14)
        lay.setSpacing(6)

        lay.addWidget(section("Source"))
        row = QHBoxLayout()
        self.path_edit = QLineEdit()
        self.path_edit.setReadOnly(True)
        self.path_edit.setPlaceholderText("No recording loaded")
        self.open_btn = QPushButton("OPEN…")
        self.open_btn.clicked.connect(self._open_file)
        row.addWidget(self.path_edit, 1)
        row.addWidget(self.open_btn)
        lay.addLayout(row)
        self.summary = hint("CSV or Parquet: timestamp, frame_name, sig_name, sig_val, unit")
        lay.addWidget(self.summary)
        self.report_btn = QPushButton()
        self.report_btn.clicked.connect(self._show_report)
        self.report_btn.hide()
        lay.addWidget(self.report_btn)

        lay.addWidget(section("Time window"))
        grid = QGridLayout()
        grid.setHorizontalSpacing(8)
        grid.setVerticalSpacing(6)
        self.from_edit, self.to_edit = QLineEdit(), QLineEdit()
        for i, (label, edit) in enumerate((("From", self.from_edit), ("To", self.to_edit))):
            edit.setPlaceholderText("HH:MM:SS.mmm")
            edit.editingFinished.connect(self._on_clock_edited)
            grid.addWidget(QLabel(label), i, 0)
            grid.addWidget(edit, i, 1)
        lay.addLayout(grid)
        self.range_slider = RangeSlider()
        self.range_slider.rangeChanged.connect(self._on_slider_moved)
        self.range_slider.rangeCommitted.connect(lambda *_: self._rebuild())
        lay.addWidget(self.range_slider)
        self.window_hint = hint()
        lay.addWidget(self.window_hint)

        lay.addWidget(section("Frames"))
        frow = QHBoxLayout()
        self.frames_summary = QLabel("—")
        self.frames_btn = QPushButton("SELECT…")
        self.frames_btn.setToolTip("Choose which frames are replayed")
        self.frames_btn.clicked.connect(self._select_frames)
        frow.addWidget(self.frames_summary, 1)
        frow.addWidget(self.frames_btn)
        lay.addLayout(frow)
        lay.addStretch(1)

        return frame

    def _build_center(self) -> QWidget:
        w = QWidget()
        lay = QVBoxLayout(w)
        lay.setContentsMargins(18, 14, 18, 10)
        lay.setSpacing(6)
        self.readout = QLabel("No recording")
        self.readout.setProperty("role", "readout")
        glow(self.readout)
        self.subline = QLabel("Open a CSV or Parquet recording to replay it on the bus.")
        self.subline.setProperty("role", "dim")
        lay.addWidget(self.readout)
        lay.addWidget(self.subline)
        srow = QHBoxLayout()
        srow.setSpacing(12)
        self.seek = QSlider(Qt.Orientation.Horizontal)
        self.seek.setToolTip("Drag to seek while paused or stopped")
        self.seek.valueChanged.connect(self._on_seek)
        srow.addWidget(self.seek, 1)
        lay.addLayout(srow)
        lay.addLayout(self._build_playback())
        lay.addSpacing(4)

        self.model = InstanceModel()
        self.table = QTableView()
        self.table.setModel(self.model)
        self.table.setSelectionBehavior(QAbstractItemView.SelectionBehavior.SelectRows)
        self.table.setSelectionMode(QAbstractItemView.SelectionMode.SingleSelection)
        self.table.setShowGrid(False)
        self.table.setWordWrap(False)
        self.table.setAlternatingRowColors(True)
        self.table.verticalHeader().hide()
        self.table.verticalHeader().setDefaultSectionSize(20)
        self.table.doubleClicked.connect(lambda idx: self._seek_to(idx.row()))
        self.table.setToolTip("Double-click a row to seek to it while paused or stopped")
        header = self.table.horizontalHeader()
        header.setDefaultAlignment(Qt.AlignmentFlag.AlignLeft | Qt.AlignmentFlag.AlignVCenter)
        header.setHighlightSections(False)
        for col, width in enumerate((60, 150, 92, 250, 40, 210)):
            self.table.setColumnWidth(col, width)
        header.setStretchLastSection(True)
        lay.addWidget(self.table, 1)
        return w

    def _build_playback(self) -> QHBoxLayout:
        row = QHBoxLayout()
        row.setSpacing(8)
        row.addWidget(QLabel("Speed"))
        self.speed_combo = QComboBox()
        for s in SPEEDS:
            self.speed_combo.addItem(f"{s:g}×", s)
        self.speed_combo.setCurrentIndex(SPEEDS.index(1.0))
        self.speed_combo.currentIndexChanged.connect(lambda _: self.load_changed.emit())
        row.addWidget(self.speed_combo)
        row.addSpacing(16)
        self.cycle_check = QCheckBox("Cycle")
        self.cycle_check.setToolTip("Start again from the first instance after the last one")
        self.cycle_check.toggled.connect(lambda _: self._rebuild(keep_position=True))
        row.addWidget(self.cycle_check)
        row.addSpacing(12)
        row.addWidget(QLabel("Loop gap"))
        self.gap_spin = QSpinBox()
        self.gap_spin.setRange(0, 3_600_000)
        self.gap_spin.setSuffix(" ms")
        self.gap_spin.setMinimumWidth(110)
        self.gap_spin.setToolTip("Pause between the last frame and the next loop's first frame")
        self.gap_spin.editingFinished.connect(lambda: self._rebuild(keep_position=True))
        row.addWidget(self.gap_spin)
        self.loop_label = QLabel("Loop 0")
        self.loop_label.setProperty("role", "dim")
        row.addSpacing(8)
        row.addWidget(self.loop_label)
        row.addStretch(1)
        return row

    # ---------------------------------------------------------------- loading

    def set_dbc(self, dbc: Dbc) -> None:
        self.dbc = dbc
        if self._path is not None:
            self.load(self._path)

    def _open_file(self) -> None:
        start = str(self._path.parent) if self._path else str(Path.home())
        path, _ = QFileDialog.getOpenFileName(
            self, "Open recording", start, "Recordings (*.csv *.parquet *.pq);;All files (*)"
        )
        if path:
            self.load(Path(path))

    def load(self, path: Path, sync: bool = False) -> None:
        if self.dbc is None:
            self.status.emit("error", "load a DBC first")
            return
        self._path = Path(path)
        self.path_edit.setText("Loading…")
        self.setEnabled(False)
        if sync:
            _LoadTask(self._path, self.dbc, self._signals).run()
        else:
            QThreadPool.globalInstance().start(_LoadTask(self._path, self.dbc, self._signals))

    def _on_loaded(self, rec: Recording | None, report: LoadReport | None, error: str) -> None:
        self.setEnabled(True)
        if rec is None:
            self.path_edit.setText(self._path.name if self._path else "")
            blink(self.path_edit)
            self.status.emit("error", error)
            self._path = None if self.recording is None else self.recording.path
            return
        self.recording, self.report = rec, report
        self.path_edit.setText(rec.path.name)
        self.path_edit.setToolTip(str(rec.path))
        span_ns = rec.end_ns - rec.start_ns
        self.summary.setText(
            f"{len(rec.instances):,} instances · {len(rec.frame_counts)} frames · {_fmt_span(span_ns)}"
        )
        errors = sum(1 for e in report.entries if e.level == "error")
        if report.entries:
            marker = "[!] " if errors else ""
            self.report_btn.setText(f"{marker}{report.skipped_instances:,} skipped · {len(report.entries):,} notes · REPORT")
            set_state(self.report_btn, "warn" if errors else "")
            self.report_btn.show()
        else:
            self.report_btn.hide()

        self._frame_items = [
            ChecklistItem(name, format_id(i.frame.arbitration_id, i.frame.is_extended), count)
            for name, count in sorted(rec.frame_counts.items())
            for i in [next(x for x in rec.instances if x.frame.name == name)]
        ]
        self._frames_checked = [i.name for i in self._frame_items]
        self.range_slider.set_bounds(0, span_ns // MS + 1)
        self._window = (rec.start_ns, rec.end_ns)
        multi_day = local_dt(rec.start_ns, rec.utc_offset).date() != local_dt(rec.end_ns, rec.utc_offset).date()
        self.window_hint.setText(
            f"Recording runs {fmt_clock(rec.start_ns, rec.utc_offset, multi_day)} – "
            f"{fmt_clock(rec.end_ns, rec.utc_offset, multi_day)} (UTC{_fmt_offset(rec.utc_offset)})"
        )
        if self._pending_state:
            self._apply_saved_filters(self._pending_state)
            self._pending_state = None
        self._sync_window_widgets()
        self._rebuild()
        self._sync_enabled()
        level = "warn" if errors else "info"
        self.status.emit(level, f"loaded {rec.path.name}: {len(rec.instances):,} instances"
                         + (f", {report.skipped_instances:,} skipped (see REPORT)" if errors else ""))

    def _select_frames(self) -> None:
        if not self._frame_items:
            return
        dialog = FramesDialog(self._frame_items, self._frames_checked, self)
        if dialog.exec():
            self._frames_checked = dialog.checked()
            self._rebuild()

    def _update_frames_summary(self) -> None:
        total, n = len(self._frame_items), len(self._frames_checked)
        if not total:
            self.frames_summary.setText("—")
        elif n == total:
            self.frames_summary.setText(f"All {total} frames")
        else:
            self.frames_summary.setText(f"{n} of {total} selected")
        set_state(self.frames_summary, "warn" if total and n == 0 else "")

    def _show_report(self) -> None:
        if self.report:
            ReportDialog(self.report, self).exec()

    # ---------------------------------------------------------------- filters

    def _multi_day(self) -> bool:
        rec = self.recording
        return local_dt(rec.start_ns, rec.utc_offset).date() != local_dt(rec.end_ns, rec.utc_offset).date()

    def _sync_window_widgets(self) -> None:
        rec = self.recording
        lo, hi = self._window
        self.from_edit.setText(fmt_clock(lo, rec.utc_offset, self._multi_day()))
        self.to_edit.setText(fmt_clock(hi, rec.utc_offset, self._multi_day()))
        self.range_slider.set_range((lo - rec.start_ns) // MS, -(-(hi - rec.start_ns) // MS))

    def _on_slider_moved(self, lo_ms: int, hi_ms: int) -> None:
        rec = self.recording
        if rec is None:
            return
        lo = rec.start_ns + lo_ms * MS
        hi = min(rec.start_ns + hi_ms * MS, rec.end_ns)
        if hi_ms * MS >= rec.end_ns - rec.start_ns:
            hi = rec.end_ns
        self._window = (lo, hi)
        self.from_edit.setText(fmt_clock(lo, rec.utc_offset, self._multi_day()))
        self.to_edit.setText(fmt_clock(hi, rec.utc_offset, self._multi_day()))

    def _on_clock_edited(self) -> None:
        rec = self.recording
        if rec is None:
            return
        edit = self.sender()
        ns = parse_clock(edit.text(), rec)
        lo, hi = self._window
        if ns is not None and edit is self.to_edit and edit.text().count(".") and len(edit.text().split(".")[-1]) <= 3:
            ns += MS - 1  # "…:43.066" includes everything within that millisecond
        problem = None
        if ns is None:
            problem = f"{edit.text()!r} is not a time (use HH:MM:SS.mmm)"
        elif not rec.start_ns - MS <= ns <= rec.end_ns + MS:
            problem = "time is outside the recording"
        elif (edit is self.from_edit and ns > hi) or (edit is self.to_edit and ns < lo):
            problem = "From must not be later than To"
        if problem:
            self.status.emit("error", problem)
            blink(edit)
            self._sync_window_widgets()
            return
        ns = min(max(ns, rec.start_ns), rec.end_ns)
        set_state(edit, "")
        self._window = (ns, hi) if edit is self.from_edit else (lo, ns)
        self._sync_window_widgets()
        self._rebuild()

    def _filter(self) -> ReplayFilter:
        rec = self.recording
        checked = self._frames_checked
        frames = None if len(checked) == len(rec.frame_counts) else frozenset(checked)
        lo, hi = self._window
        return ReplayFilter(
            start_ns=None if lo <= rec.start_ns else lo,
            end_ns=None if hi >= rec.end_ns else hi,
            frames=frames,
        )

    def _rebuild(self, keep_position: bool = False) -> None:
        if self.recording is None:
            return
        position = self.schedule.position if (keep_position and self.schedule) else 0
        self.schedule = ReplaySchedule(
            self.recording, self._filter(), self.cycle_check.isChecked(), self.gap_spin.value() / 1000
        )
        self.schedule.seek(position)
        self.model.set_schedule(self.schedule, self.recording.utc_offset)
        total = self.schedule.total
        self._bits_per_s = None
        if total >= 2:
            first, last = self.schedule.instance(0).t_ns, self.schedule.instance(total - 1).t_ns
            if last > first:
                bits = sum(
                    frame_bits(len(self.schedule.instance(i).frame.data), self.schedule.instance(i).frame.is_extended)
                    for i in range(total)
                )
                self._bits_per_s = bits / ((last - first) / 1e9)
        self.seek.blockSignals(True)
        self.seek.setRange(0, max(total - 1, 0))
        self.seek.setValue(min(position, max(total - 1, 0)))
        self.seek.blockSignals(False)
        self._show_position(min(position, total - 1) if total else None)
        self._update_frames_summary()
        self.load_changed.emit()

    # ---------------------------------------------------------------- position

    def _show_position(self, index: int | None, move_table: bool = True) -> None:
        s = self.schedule
        if s is None or s.total == 0:
            self.readout.setText("No instances in filter" if self.recording else "No recording")
            self.subline.setText("Widen the time window or select more frames." if self.recording else
                                 "Open a CSV or Parquet recording to replay it on the bus.")
            return
        index = min(max(index or 0, 0), s.total - 1)
        inst = s.instance(index)
        self.readout.setText(f"Instance {index + 1:,} / {s.total:,}")
        self.subline.setText(
            f"{fmt_clock(inst.t_ns, self.recording.utc_offset, self._multi_day(), 6)}   {inst.frame.name}"
        )
        self.loop_label.setText(f"Loop {s.loop:,}")
        if move_table:
            self.table.selectRow(index)
            self.table.scrollTo(self.model.index(index, 0), QAbstractItemView.ScrollHint.PositionAtCenter)

    def _on_seek(self, value: int) -> None:
        if self._run_state == "running" or self.schedule is None:
            return
        self.schedule.seek(value)
        self._show_position(value)

    def _seek_to(self, row: int) -> None:
        if self._run_state != "running":
            self.seek.setValue(row)
            self._on_seek(row)

    def on_records(self, records: list[TxRecord]) -> None:
        if records[-1].index is not None:
            self._latest_index = records[-1].index  # shown by _refresh_readout, at most every READOUT_MS

    def _refresh_readout(self, move_table: bool = False) -> None:
        index, self._latest_index = self._latest_index, None
        if index is None or self.schedule is None:
            return
        self.seek.blockSignals(True)
        self.seek.setValue(index)
        self.seek.blockSignals(False)
        self._show_position(index, move_table)

    def on_finished(self) -> None:
        if self.schedule and self.schedule.total:
            self._show_position(self.schedule.total - 1)

    # ---------------------------------------------------------------- ModeView

    def build_schedule(self) -> ReplaySchedule | None:
        if self.recording is None or self.schedule is None:
            self.status.emit("warn", "open a recording first")
            return None
        if self.schedule.total == 0:
            self.status.emit("warn", "no instances in filter")
            return None
        if self.schedule.position >= self.schedule.total:
            self.schedule.seek(0)
        return self.schedule

    def speed(self) -> float:
        return float(self.speed_combo.currentData())

    def reset(self) -> None:
        self._rebuild()

    def set_run_state(self, state: RunState) -> None:
        self._run_state = state
        if state == "running":
            self._readout_timer.start()
        else:
            self._readout_timer.stop()
            self._latest_index = self._latest_index if self._latest_index is not None else self.seek.value()
            self._refresh_readout(move_table=True)
        self._sync_enabled()

    def _sync_enabled(self) -> None:
        stopped = self._run_state == "stopped"
        loaded = self.recording is not None
        self.open_btn.setEnabled(stopped)
        for w in (self.from_edit, self.to_edit, self.range_slider, self.speed_combo, self.cycle_check, self.gap_spin):
            w.setEnabled(stopped and loaded)
        self.frames_btn.setEnabled(stopped and loaded)
        self.seek.setEnabled(loaded and self._run_state != "running")

    def estimated_load(self, bitrate: int) -> float | None:
        if self._bits_per_s is None:
            return None
        return self._bits_per_s * self.speed() / bitrate * 100

    def refresh_theme(self) -> None:
        glow(self.readout)
        self.range_slider.update()

    # ---------------------------------------------------------------- session

    def save_state(self, s: QSettings) -> None:
        state = {
            "file": str(self._path) if self._path else "",
            "speed": self.speed(),
            "cycle": self.cycle_check.isChecked(),
            "gap_ms": self.gap_spin.value(),
        }
        if self.recording:
            state["frames"] = self._frames_checked
            state["window"] = list(self._window)
        s.setValue("replay/state", json.dumps(state))

    def restore_state(self, s: QSettings) -> None:
        try:
            state = json.loads(s.value("replay/state", "") or "{}")
        except json.JSONDecodeError:
            return
        if state.get("speed") in SPEEDS:
            self.speed_combo.setCurrentIndex(SPEEDS.index(state["speed"]))
        self.cycle_check.blockSignals(True)
        self.cycle_check.setChecked(bool(state.get("cycle")))
        self.cycle_check.blockSignals(False)
        self.gap_spin.setValue(int(state.get("gap_ms", 0)))
        path = Path(state["file"]) if state.get("file") else None
        if path and path.is_file() and self.dbc is not None:
            self._pending_state = state
            self.load(path)

    def _apply_saved_filters(self, state: dict) -> None:
        rec = self.recording
        if "frames" in state:
            known = {i.name for i in self._frame_items}
            self._frames_checked = [n for n in state["frames"] if n in known]
        window = state.get("window")
        if window and len(window) == 2:
            lo, hi = (min(max(int(v), rec.start_ns), rec.end_ns) for v in window)
            if lo <= hi:
                self._window = (lo, hi)


def _fmt_span(ns: int) -> str:
    total_ms = ns // MS
    h, rem = divmod(total_ms, 3_600_000)
    m, rem = divmod(rem, 60_000)
    s, ms = divmod(rem, 1000)
    return f"{h:d}:{m:02d}:{s:02d}.{ms:03d}"


def _fmt_offset(offset: timedelta) -> str:
    minutes = int(offset.total_seconds() // 60)
    sign = "+" if minutes >= 0 else "-"
    return f"{sign}{abs(minutes) // 60:02d}:{abs(minutes) % 60:02d}"
