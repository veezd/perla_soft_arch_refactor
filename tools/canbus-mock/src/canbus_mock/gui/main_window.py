"""Main window: toolbar (mode, run controls, interface, DBC), mode views, bus log, status bar."""

from __future__ import annotations

from collections import deque
from pathlib import Path

from PySide6.QtCore import QSettings, QSize, Qt, QTimer
from PySide6.QtWidgets import (
    QApplication,
    QButtonGroup,
    QComboBox,
    QFileDialog,
    QLabel,
    QMainWindow,
    QSizePolicy,
    QStackedWidget,
    QToolBar,
    QToolButton,
    QVBoxLayout,
    QWidget,
)

from canbus_mock.core.bus import SocketCanSink, list_interfaces
from canbus_mock.core.busload import DEFAULT_BITRATE, frame_bits, load_level
from canbus_mock.core.dbc import Dbc, DbcError, find_repo_dbc
from canbus_mock.core.engine import SendEngine, SendError, Stats
from canbus_mock.gui.bus_log import BusLogStrip
from canbus_mock.gui.crt import CrtOverlay
from canbus_mock.gui.mode_view import ModeView, RunState
from canbus_mock.gui.settings_dialog import SettingsDialog
from canbus_mock.gui.theme import Theme, apply_theme, blink, current_theme, glow, icon, set_state

DRAIN_MS = 100  # every GUI refresh competes with the send thread for the GIL; 10 Hz is plenty
IFACE_POLL_MS = 2000
NO_IFACE_HINT = "no CAN interface: run sudo scripts/setup-vcan.sh"
STATE_TEXT = {"stopped": "█ STOPPED", "running": "█ RUNNING", "paused": "▌▌ PAUSED"}


class MainWindow(QMainWindow):
    def __init__(self, settings: QSettings, replay: ModeView | None = None, generator: ModeView | None = None) -> None:
        super().__init__()
        self.settings = settings
        self.setWindowTitle("canbus-mock")
        self.setMinimumSize(1100, 620)
        self.engine = SendEngine()
        self.sink: SocketCanSink | None = None
        self.dbc: Dbc | None = None
        self.run_state: RunState = "stopped"
        self.bitrate = int(settings.value("bitrate", DEFAULT_BITRATE))
        self._window: deque[tuple[float, int]] = deque()  # (t, bits) of the last second

        from canbus_mock.gui.generator_view import GeneratorView
        from canbus_mock.gui.replay_view import ReplayView

        self.replay = replay or ReplayView()
        self.generator = generator or GeneratorView()
        self.views: list[ModeView] = [self.replay, self.generator]
        self.stack = QStackedWidget()
        for v in self.views:
            self.stack.addWidget(v)
            v.status.connect(self.show_status)
            v.load_changed.connect(self._update_load)
        self.bus_log = BusLogStrip(self)
        central = QWidget()
        column = QVBoxLayout(central)
        column.setContentsMargins(0, 0, 0, 0)
        column.setSpacing(0)
        column.addWidget(self.stack, 1)
        column.addWidget(self.bus_log)
        self.setCentralWidget(central)

        self._build_toolbar()
        self._build_statusbar()
        self.overlay = CrtOverlay(self)
        self.overlay.set_enabled(current_theme().crt)

        self._drain_timer = QTimer(self, interval=DRAIN_MS, timeout=self._drain)
        self._drain_timer.start()
        self._iface_timer = QTimer(self, interval=IFACE_POLL_MS, timeout=self._refresh_ifaces)
        self._iface_timer.start()

        self._restore()
        self._set_run_state("stopped")

    # ---------------------------------------------------------------- layout

    def _build_toolbar(self) -> None:
        tb = QToolBar("Main")
        tb.setObjectName("mainToolbar")
        tb.setMovable(False)
        tb.setFloatable(False)
        tb.setIconSize(QSize(16, 16))
        self.addToolBar(tb)

        self.mode_group = QButtonGroup(self)
        self.mode_buttons = []
        for i, label in enumerate(("REPLAY", "GENERATOR")):
            b = QToolButton(text=label, checkable=True)
            b.setProperty("role", "segment")
            self.mode_group.addButton(b, i)
            tb.addWidget(b)
            self.mode_buttons.append(b)
        self.mode_group.idClicked.connect(self._switch_mode)
        tb.addSeparator()

        self.play_btn = QToolButton(text="PLAY")
        self.play_btn.setProperty("role", "segment")
        self.play_btn.setToolTip("Start sending (Space)")
        self.play_btn.setShortcut("Space")
        self.pause_btn = QToolButton(text="PAUSE")
        self.pause_btn.setProperty("role", "segment")
        self.stop_btn = QToolButton(text="STOP")
        self.stop_btn.setProperty("role", "segment")
        self.stop_btn.setShortcut("Esc")
        self.play_btn.clicked.connect(self.play)
        self.pause_btn.clicked.connect(self.pause)
        self.stop_btn.clicked.connect(self.stop)
        tb.addWidget(self.play_btn)
        self.pause_action = tb.addWidget(self.pause_btn)
        tb.addWidget(self.stop_btn)
        tb.addSeparator()

        tb.addWidget(QLabel("IFACE"))
        self.iface_combo = QComboBox()
        self.iface_combo.setEditable(True)
        self.iface_combo.setMinimumWidth(130)
        self.iface_combo.lineEdit().setPlaceholderText("vcan0")
        self.iface_combo.currentTextChanged.connect(lambda _: self._update_iface_light())
        tb.addWidget(self.iface_combo)
        self.iface_refresh = QToolButton(text="↻")
        self.iface_refresh.setToolTip("Rescan CAN interfaces")
        self.iface_refresh.clicked.connect(self._refresh_ifaces)
        tb.addWidget(self.iface_refresh)
        self.iface_light = QLabel()
        tb.addWidget(self.iface_light)
        tb.addSeparator()

        tb.addWidget(QLabel("DBC"))
        self.dbc_label = QLabel("—")
        self.dbc_label.setProperty("role", "dim")
        tb.addWidget(self.dbc_label)
        self.dbc_open = QToolButton(text="OPEN…")
        self.dbc_open.clicked.connect(self._open_dbc)
        self.dbc_reload = QToolButton(text="RELOAD")
        self.dbc_reload.clicked.connect(lambda: self.load_dbc(self.dbc.path if self.dbc else None))
        tb.addWidget(self.dbc_open)
        tb.addWidget(self.dbc_reload)

        spacer = QWidget()
        spacer.setSizePolicy(QSizePolicy.Policy.Expanding, QSizePolicy.Policy.Preferred)
        spacer.setStyleSheet("background: transparent;")
        tb.addWidget(spacer)
        self.settings_btn = QToolButton()
        self.settings_btn.setIcon(icon("cog"))
        self.settings_btn.setToolTip("Settings")
        self.settings_btn.clicked.connect(self._open_settings)
        tb.addWidget(self.settings_btn)

    def _build_statusbar(self) -> None:
        sb = self.statusBar()
        sb.setSizeGripEnabled(False)
        self.state_label = QLabel()
        self.state_label.setProperty("role", "readout")
        self.state_label.setStyleSheet("font-size: 13px; padding: 2px 12px;")
        self.load_label = QLabel()
        self.message_label = QLabel()
        self.message_label.setTextInteractionFlags(Qt.TextInteractionFlag.TextSelectableByMouse)
        sb.addWidget(self.state_label)
        sb.addWidget(self.load_label)
        sb.addWidget(self.message_label)
        filler = QWidget()
        filler.setStyleSheet("background: transparent;")
        sb.addWidget(filler, 1)
        glow(self.state_label)
        self._message_timer = QTimer(self, singleShot=True, timeout=lambda: self._set_message("", ""))

    # ---------------------------------------------------------------- run control

    @property
    def view(self) -> ModeView:
        return self.stack.currentWidget()

    def play(self) -> None:
        if self.run_state == "running":
            return
        schedule = self.view.build_schedule()
        if schedule is None:
            return
        iface = self.iface_combo.currentText().strip()
        if not iface:
            self.show_status("error", "choose a CAN interface first")
            blink(self.iface_combo)
            return
        try:
            self.sink = SocketCanSink(iface)
        except SendError as e:
            self.show_status("error", f"{e}. {NO_IFACE_HINT}")
            blink(self.iface_combo)
            return
        if self.run_state == "stopped":
            self.engine.stats = Stats()
            self._window.clear()
        self.engine.start(schedule, self.sink, self.view.speed())
        self._set_run_state("running")

    def pause(self) -> None:
        if self.run_state != "running" or not self.view.supports_pause:
            return
        self._halt()
        self._set_run_state("paused")

    def stop(self) -> None:
        if self.run_state == "stopped":
            return
        self._halt()
        self.view.reset()
        self._set_run_state("stopped")

    def _halt(self) -> None:
        self.engine.stop()
        self._consume_records()
        if self.sink is not None:
            self.sink.close()
            self.sink = None

    def _set_run_state(self, state: RunState) -> None:
        self.run_state = state
        stopped = state == "stopped"
        for b in self.mode_buttons:
            b.setEnabled(stopped)
        for w in (self.iface_combo, self.iface_refresh, self.dbc_open, self.dbc_reload):
            w.setEnabled(stopped)
        self.play_btn.setEnabled(state != "running" and self.dbc is not None)
        self.play_btn.setChecked(False)
        self.pause_action.setVisible(self.view.supports_pause)
        self.pause_btn.setEnabled(state == "running")
        self.stop_btn.setEnabled(not stopped)
        self.state_label.setText(STATE_TEXT[state])
        self.view.set_run_state(state)
        self._update_load()

    def _drain(self) -> None:
        self._consume_records()
        if self.run_state == "running":
            self._update_load()
            if not self.engine.running:
                self._on_engine_ended()

    def _consume_records(self) -> None:
        records = self.engine.drain()
        if records:
            self.bus_log.append(records)
            self.view.on_records(records)
            for r in records:
                self._window.append((r.t, frame_bits(len(r.frame.data), r.frame.is_extended)))
        if self._window:
            horizon = self._window[-1][0] - 1.0
            while self._window and self._window[0][0] < horizon:
                self._window.popleft()
        s = self.engine.stats
        self.bus_log.set_counters(len(self._window) if self.run_state == "running" else 0, s.sent, s.late, s.errors)

    def _on_engine_ended(self) -> None:
        error, finished = self.engine.error, self.engine.finished
        self._halt()
        self._set_run_state("stopped")
        if error:
            self.show_status("error", f"sending stopped: {error}")
        elif finished:
            self.view.on_finished()
            self.show_status("info", "finished")

    def _update_load(self) -> None:
        if self.run_state == "running":
            bits = sum(b for _, b in self._window)
            percent, prefix = bits / self.bitrate * 100, "BUS"
        else:
            percent, prefix = self.view.estimated_load(self.bitrate), "EST. BUS"
        if percent is None:
            self.load_label.setText(f"{prefix} LOAD —")
            set_state(self.load_label, "")
            return
        level = load_level(percent)
        marker = {"ok": "", "warn": "[!] ", "error": "[X] "}[level]
        self.load_label.setText(f"{marker}{prefix} LOAD {percent:5.1f} % @ {self.bitrate // 1000} kbit/s")
        set_state(self.load_label, "" if level == "ok" else level)

    # ---------------------------------------------------------------- mode, iface, dbc

    def _switch_mode(self, index: int) -> None:
        if self.run_state != "stopped":
            self.mode_buttons[self.stack.currentIndex()].setChecked(True)
            return
        self.stack.setCurrentIndex(index)
        self.mode_buttons[index].setChecked(True)
        self._set_run_state("stopped")

    def _refresh_ifaces(self) -> None:
        if self.run_state != "stopped":
            self._update_iface_light()
            return
        current = self.iface_combo.currentText()
        names = [i.name for i in list_interfaces()]
        existing = [self.iface_combo.itemText(i) for i in range(self.iface_combo.count())]
        if names != existing:
            self.iface_combo.blockSignals(True)
            self.iface_combo.clear()
            self.iface_combo.addItems(names)
            self.iface_combo.setCurrentText(current or (names[0] if names else ""))
            self.iface_combo.blockSignals(False)
        self._update_iface_light()

    def _update_iface_light(self) -> None:
        name = self.iface_combo.currentText().strip()
        ifaces = {i.name: i for i in list_interfaces()}
        if not ifaces:
            self.iface_light.setText("[!] NONE")
            self.iface_light.setToolTip(NO_IFACE_HINT)
            set_state(self.iface_light, "warn")
        elif name in ifaces and ifaces[name].up:
            self.iface_light.setText("█ UP")
            self.iface_light.setToolTip(f"{name} is up")
            set_state(self.iface_light, "")
        else:
            self.iface_light.setText("[!] DOWN" if name in ifaces else "[!] ABSENT")
            self.iface_light.setToolTip(f"{name or 'interface'} is not up. {NO_IFACE_HINT}")
            set_state(self.iface_light, "warn")

    def load_dbc(self, path: Path | None) -> None:
        if path is None:
            self.show_status("error", "no DBC found: use OPEN… to choose can-db/CAN_DB.dbc")
            return
        try:
            dbc = Dbc.load(Path(path))
        except DbcError as e:
            self.show_status("error", str(e))
            return
        self.dbc = dbc
        self.dbc_label.setText(dbc.path.name)
        self.dbc_label.setToolTip(str(dbc.path))
        for v in self.views:
            v.set_dbc(dbc)
        self._set_run_state(self.run_state)
        self.show_status("info", f"loaded {dbc.path.name}: {len(dbc.frames)} frames")

    def _open_dbc(self) -> None:
        start = str(self.dbc.path.parent) if self.dbc else ""
        path, _ = QFileDialog.getOpenFileName(self, "Open DBC", start, "DBC files (*.dbc);;All files (*)")
        if path:
            self.load_dbc(Path(path))

    # ---------------------------------------------------------------- settings, status, session

    def _open_settings(self) -> None:
        dialog = SettingsDialog(current_theme(), self.bitrate, self)
        if dialog.exec():
            theme, self.bitrate = dialog.result_values()
            self.apply_theme(theme)
            self._update_load()

    def apply_theme(self, theme: Theme) -> None:
        apply_theme(QApplication.instance(), theme)
        self.overlay.set_enabled(theme.crt)
        glow(self.state_label)
        self.settings_btn.setIcon(icon("cog"))
        self.bus_log.refresh_theme()
        for v in self.views:
            if hasattr(v, "refresh_theme"):
                v.refresh_theme()

    def show_status(self, level: str, text: str) -> None:
        prefix = {"warn": "WARN ", "error": "ERR "}.get(level, "")
        self._set_message(prefix + text, level if level in ("warn", "error") else "")
        if level == "error":
            blink(self.message_label)
        self._message_timer.start(12_000 if level == "error" else 6_000)

    def _set_message(self, text: str, state: str) -> None:
        self.message_label.setText(text)
        set_state(self.message_label, state)

    def _restore(self) -> None:
        s = self.settings
        if s.value("geometry"):
            self.restoreGeometry(s.value("geometry"))
        else:
            self.resize(1440, 900)
        if s.value("windowState"):
            self.restoreState(s.value("windowState"))
        self._refresh_ifaces()
        self.iface_combo.setCurrentText(s.value("iface", "") or self.iface_combo.currentText() or "vcan0")
        stored = s.value("dbcPath", "")
        path = Path(stored) if stored and Path(stored).is_file() else (
            find_repo_dbc(Path.cwd()) or find_repo_dbc(Path(__file__))
        )
        self.load_dbc(path)
        for v in self.views:
            v.restore_state(s)
        self.bus_log.restore_state(s)
        mode = int(s.value("mode", 0))
        self.stack.setCurrentIndex(mode)
        self.mode_buttons[mode].setChecked(True)

    def closeEvent(self, event) -> None:
        if self.run_state != "stopped":
            self._halt()
        s = self.settings
        s.setValue("geometry", self.saveGeometry())
        s.setValue("windowState", self.saveState())
        s.setValue("iface", self.iface_combo.currentText())
        s.setValue("mode", self.stack.currentIndex())
        s.setValue("dbcPath", str(self.dbc.path) if self.dbc else "")
        s.setValue("bitrate", self.bitrate)
        theme = current_theme()
        s.setValue("phosphor", theme.phosphor)
        s.setValue("crt", theme.crt)
        for v in self.views:
            v.save_state(s)
        self.bus_log.save_state(s)
        self.bus_log.window.close()
        s.sync()
        super().closeEvent(event)
