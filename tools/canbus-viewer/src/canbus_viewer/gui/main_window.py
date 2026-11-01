"""Main window: toolbar (server, connect, link, DBC), FILTER/FRAMES panel, LATEST tree, log strip, status bar."""

from __future__ import annotations

import time
from collections import deque
from collections.abc import Callable
from pathlib import Path

from PySide6.QtCore import QModelIndex, QSettings, QSize, Qt, QTimer
from PySide6.QtGui import QKeySequence, QShortcut
from PySide6.QtWidgets import (
    QAbstractItemView,
    QApplication,
    QFileDialog,
    QHBoxLayout,
    QHeaderView,
    QLabel,
    QLineEdit,
    QMainWindow,
    QMessageBox,
    QPushButton,
    QSizePolicy,
    QToolBar,
    QToolButton,
    QTreeView,
    QVBoxLayout,
    QWidget,
)

from canbus_viewer.core.client import BridgeClient, LinkEvent, LinkState
from canbus_viewer.core.dbc import Dbc, DbcError, find_repo_dbc, load_dbc
from canbus_viewer.core.filtering import FrameFilter
from canbus_viewer.core.formatting import format_id
from canbus_viewer.core.frames import FrameInstance
from canbus_viewer.core.log import LogBook
from canbus_viewer.core.store import DEFAULT_DEPTH, MAX_DEPTH, FrameStore
from canbus_viewer.core.stubs import Stubs, StubsError, find_grpc_gen, load_stubs
from canbus_viewer.gui.crt import CrtOverlay
from canbus_viewer.gui.history_window import HistoryWindow
from canbus_viewer.gui.latest_model import Col, LatestModel
from canbus_viewer.gui.layout import hint, panel, section
from canbus_viewer.gui.log_window import LogStrip
from canbus_viewer.gui.settings_dialog import SettingsDialog
from canbus_viewer.gui.theme import (
    Theme,
    apply_theme,
    blink,
    current_theme,
    enable_clear_button,
    glow,
    icon,
    set_state,
)
from canbus_viewer.gui.widgets.frame_checklist import ChecklistItem, FrameChecklist

DRAIN_MS = 100  # the stream thread shares the GIL with the GUI; 10 Hz is plenty for humans
DEFAULT_SERVER = "localhost:50051"
NOT_IN_DBC_GROUP = "(not in DBC)"
LINK_TEXT = {
    LinkState.OFFLINE: "○ OFFLINE",
    LinkState.CONNECTING: "◌ CONNECTING",
    LinkState.LIVE: "█ LIVE",
    LinkState.RETRYING: "[!] RETRY",
}

StubsLoader = Callable[[], Stubs]


def default_stubs_loader() -> Stubs:
    return load_stubs(find_grpc_gen(Path.cwd()) or find_grpc_gen(Path(__file__)))


def _ids_to_text(ids) -> str:
    return ",".join(f"{i:X}" for i in sorted(ids))


def _ids_from_text(text) -> set[int]:
    out = set()
    for part in str(text or "").split(","):
        try:
            out.add(int(part, 16))
        except ValueError:
            pass
    return out


class MainWindow(QMainWindow):
    def __init__(self, settings: QSettings, stubs_loader: StubsLoader = default_stubs_loader, interactive: bool = True) -> None:
        super().__init__()
        self.settings = settings
        self.interactive = interactive
        self._stubs_loader = stubs_loader
        self.setWindowTitle("canbus-viewer")
        self.setMinimumSize(1100, 620)

        self.log = LogBook()
        depth = int(settings.value("historyDepth", DEFAULT_DEPTH))
        self.store = FrameStore(depth=max(1, min(MAX_DEPTH, depth)), log=self.log)
        self.stubs: Stubs | None = None
        self.client: BridgeClient | None = None
        self.dbc: Dbc | None = None
        self.wanted = False  # the user asked to be connected
        self.expanded: set[int] = _ids_from_text(settings.value("expandedIds", ""))
        self.histories: dict[int, HistoryWindow] = {}
        self._applying_expansion = False
        self._fps_window: deque[tuple[float, int]] = deque()
        self._link = LinkEvent(LinkState.OFFLINE)

        self.model = LatestModel(self.store)
        self.log_strip = LogStrip(self.log, self)
        central = QWidget()
        column = QVBoxLayout(central)
        column.setContentsMargins(0, 0, 0, 0)
        column.setSpacing(0)
        body = QHBoxLayout()
        body.setContentsMargins(0, 0, 0, 0)
        body.setSpacing(0)
        body.addWidget(self._build_left())
        body.addWidget(self._build_latest(), 1)
        column.addLayout(body, 1)
        column.addWidget(self.log_strip)
        self.setCentralWidget(central)

        self._build_toolbar()
        self._build_statusbar()
        self.overlay = CrtOverlay(self)
        self.overlay.set_enabled(current_theme().crt)

        self._drain_timer = QTimer(self, interval=DRAIN_MS, timeout=self._drain)
        self._drain_timer.start()
        self._restore()
        self._try_load_stubs(show_dialog=False)
        self._render_link()

    # ---------------------------------------------------------------- layout

    def _build_toolbar(self) -> None:
        tb = QToolBar("Main")
        tb.setObjectName("mainToolbar")
        tb.setMovable(False)
        tb.setFloatable(False)
        tb.setIconSize(QSize(16, 16))
        self.addToolBar(tb)

        tb.addWidget(QLabel("SERVER"))
        self.server_edit = QLineEdit()
        self.server_edit.setPlaceholderText(DEFAULT_SERVER)
        self.server_edit.setMinimumWidth(200)
        self.server_edit.setToolTip("can-bridge gRPC address, host:port")
        self.server_edit.returnPressed.connect(self._on_server_entered)
        tb.addWidget(self.server_edit)
        self.connect_btn = QToolButton(text="CONNECT")
        self.connect_btn.setProperty("role", "segment")
        self.connect_btn.setCheckable(True)
        self.connect_btn.setMinimumWidth(110)
        self.connect_btn.setToolTip("Subscribe to every DBC frame on can-bridge (Ctrl+Return)")
        self.connect_btn.setShortcut("Ctrl+Return")
        self.connect_btn.clicked.connect(self.toggle_connection)
        tb.addWidget(self.connect_btn)
        self.link_label = QLabel()
        self.link_label.setMinimumWidth(120)
        tb.addWidget(self.link_label)
        tb.addSeparator()

        tb.addWidget(QLabel("DBC"))
        self.dbc_label = QLabel("—")
        self.dbc_label.setProperty("role", "dim")
        tb.addWidget(self.dbc_label)
        self.dbc_open = QToolButton(text="OPEN…")
        self.dbc_open.setToolTip("Load another DBC")
        self.dbc_open.clicked.connect(self._open_dbc)
        self.dbc_reload = QToolButton(text="RELOAD")
        self.dbc_reload.setToolTip("Re-read the current DBC")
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

    def _build_left(self) -> QWidget:
        left = panel()
        layout = QVBoxLayout(left)
        layout.setContentsMargins(14, 6, 14, 10)
        layout.setSpacing(6)
        layout.addWidget(section("Filter"))
        self.filter_edit = QLineEdit()
        self.filter_edit.setPlaceholderText("ID, frame or signal…")
        enable_clear_button(self.filter_edit)
        self.filter_edit.setToolTip("Filter LATEST and FRAMES as you type (Ctrl+F)")
        self.filter_edit.textChanged.connect(self._apply_filter)
        layout.addWidget(self.filter_edit)
        layout.addWidget(section("Frames"))
        self.checklist = FrameChecklist()
        self.checklist.set_items([], _ids_from_text(self.settings.value("hiddenIds", "")))  # until a DBC loads
        self.checklist.changed.connect(self._apply_filter)
        layout.addWidget(self.checklist, 1)
        layout.addWidget(hint("Unticked frames are hidden from LATEST but still recorded. Dimmed: not received yet."))
        QShortcut(QKeySequence("Ctrl+F"), self, activated=lambda: (self.filter_edit.setFocus(), self.filter_edit.selectAll()))
        return left

    def _build_latest(self) -> QWidget:
        box = QWidget()
        layout = QVBoxLayout(box)
        layout.setContentsMargins(18, 6, 18, 10)
        layout.setSpacing(6)
        head = QHBoxLayout()
        head.setSpacing(6)
        head.addWidget(section("Latest"))
        self.seen_label = QLabel()
        self.seen_label.setProperty("role", "dim")
        self.seen_label.setStyleSheet("padding: 10px 0 4px 8px;")
        head.addWidget(self.seen_label)
        head.addStretch(1)
        for text, tip, slot in (
            ("EXPAND ALL", "Expand every visible frame", lambda: self._expand_all(True)),
            ("COLLAPSE ALL", "Collapse every visible frame", lambda: self._expand_all(False)),
            ("CLEAR", "Forget all received frames and histories", self.clear_frames),
        ):
            b = QPushButton(text)
            b.setToolTip(tip)
            b.clicked.connect(slot)
            head.addWidget(b)
        layout.addLayout(head)

        self.tree = QTreeView()
        self.tree.setModel(self.model)
        self.tree.setUniformRowHeights(True)
        self.tree.setAlternatingRowColors(False)
        self.tree.setSelectionBehavior(QAbstractItemView.SelectionBehavior.SelectRows)
        self.tree.setEditTriggers(QAbstractItemView.EditTrigger.NoEditTriggers)
        self.tree.setIndentation(16)
        self.tree.setExpandsOnDoubleClick(False)
        self.tree.setSortingEnabled(True)
        header = self.tree.header()
        header.setSortIndicatorClearable(True)
        header.setSortIndicator(-1, Qt.SortOrder.AscendingOrder)
        header.setStretchLastSection(False)
        header.setHighlightSections(False)
        header.setSectionResizeMode(Col.NAME, QHeaderView.ResizeMode.Stretch)
        for col, width in ((Col.ID, 96), (Col.VALUE, 200), (Col.UNIT, 80), (Col.COUNT, 96), (Col.RATE, 86), (Col.AGE, 86)):
            header.setSectionResizeMode(col, QHeaderView.ResizeMode.Interactive)
            self.tree.setColumnWidth(col, width)
        self.tree.doubleClicked.connect(self._open_history_at)
        for key in (Qt.Key.Key_Return, Qt.Key.Key_Enter):
            QShortcut(QKeySequence(key), self.tree, activated=lambda: self._open_history_at(self.tree.currentIndex()),
                      context=Qt.ShortcutContext.WidgetShortcut)
        self.tree.expanded.connect(lambda i: self._on_expansion(i, True))
        self.tree.collapsed.connect(lambda i: self._on_expansion(i, False))
        self.model.modelReset.connect(self._apply_expansion)
        self.model.rowsInserted.connect(self._on_rows_inserted)
        self.model.layoutChanged.connect(self._apply_expansion)
        self.empty_label = QLabel(self.tree.viewport())
        self.empty_label.setProperty("role", "hint")
        self.empty_label.setAlignment(Qt.AlignmentFlag.AlignCenter)
        self.empty_label.setAttribute(Qt.WidgetAttribute.WA_TransparentForMouseEvents)
        self._viewport = self.tree.viewport()  # plain Python reference: safe to compare during teardown
        self._viewport.installEventFilter(self)
        layout.addWidget(self.tree, 1)
        layout.addWidget(hint("Double-click a frame (or press Enter) to open its history. Click a header to sort; a third click restores arrival order."))
        return box

    def _build_statusbar(self) -> None:
        sb = self.statusBar()
        sb.setSizeGripEnabled(False)
        self.state_label = QLabel()
        self.state_label.setProperty("role", "readout")
        self.state_label.setStyleSheet("font-size: 13px; padding: 2px 12px;")
        self.rate_label = QLabel()
        self.message_label = QLabel()
        self.message_label.setTextInteractionFlags(Qt.TextInteractionFlag.TextSelectableByMouse)
        sb.addWidget(self.state_label)
        sb.addWidget(self.rate_label)
        sb.addWidget(self.message_label)
        filler = QWidget()
        filler.setStyleSheet("background: transparent;")
        sb.addWidget(filler, 1)
        glow(self.state_label)
        self._message_timer = QTimer(self, singleShot=True, timeout=lambda: self._set_message("", ""))
        self._update_rate(0)

    def eventFilter(self, obj, event) -> bool:
        if obj is self._viewport and event.type() == event.Type.Resize:
            self.empty_label.setGeometry(obj.rect())
        return False

    def _update_empty(self) -> None:
        if self.model.rowCount():
            text = ""
        elif len(self.store):
            text = "No received frame matches the filter."
        elif self.stubs is None:
            text = "gRPC stubs missing: run scripts/generate.sh from the repo root, then press CONNECT."
        elif not self.wanted:
            text = "Not connected. Enter the can-bridge address and press CONNECT."
        elif self._link.state == LinkState.LIVE:
            text = "Subscribed. Waiting for frames from can-bridge…"
        else:
            text = "Waiting for can-bridge…"
        if self.empty_label.text() != text:
            self.empty_label.setText(text)
        self.empty_label.setVisible(bool(text))

    # ---------------------------------------------------------------- stubs and connection

    def _try_load_stubs(self, show_dialog: bool) -> bool:
        if self.stubs is not None:
            return True
        try:
            self.stubs = self._stubs_loader()
        except StubsError as e:
            self.log.error("stubs", str(e))
            self.show_status("error", "gRPC stubs missing: run scripts/generate.sh")
            if show_dialog and self.interactive:
                QMessageBox.critical(self, "gRPC stubs missing", str(e))
            elif not show_dialog and self.interactive:
                QTimer.singleShot(0, lambda msg=str(e): QMessageBox.critical(self, "gRPC stubs missing", msg))
            return False
        self.client = BridgeClient(self.stubs, self.log)
        self.log.info("stubs", f"gRPC stubs loaded from {self.stubs.path}")
        return True

    def address(self) -> str:
        return self.server_edit.text().strip() or DEFAULT_SERVER

    def toggle_connection(self) -> None:
        if self.wanted:
            self.disconnect_bridge()
        else:
            self.connect_bridge()

    def connect_bridge(self) -> None:
        self.connect_btn.setChecked(False)
        if not self._try_load_stubs(show_dialog=True):
            blink(self.connect_btn)
            return
        if self.dbc is None:
            self.show_status("error", "no DBC loaded: use OPEN… to choose can-db/CAN_DB.dbc")
            blink(self.dbc_open)
            return
        self.wanted = True
        self.client.start(self.address(), self.dbc.ids)
        self._render_link()

    def disconnect_bridge(self) -> None:
        self.wanted = False
        if self.client is not None:
            self.client.stop()
            self.client.take_events()
        self._link = LinkEvent(LinkState.OFFLINE)
        self._render_link()

    def _restart_if_connected(self) -> None:
        if self.wanted and self.client is not None and self.dbc is not None:
            self.client.start(self.address(), self.dbc.ids)

    def _on_server_entered(self) -> None:
        if self.wanted and self.client is not None and self.client.address != self.address():
            self._restart_if_connected()
        elif not self.wanted:
            self.connect_bridge()

    def _render_link(self) -> None:
        event = self._link
        state = event.state
        text = LINK_TEXT[state]
        if state == LinkState.RETRYING and event.retry_in is not None:
            remaining = max(0.0, event.retry_in - (time.monotonic() - event.at))
            text = f"[!] RETRY {remaining:.1f}s"
        self.link_label.setText(text)
        self.link_label.setToolTip(event.detail)
        set_state(self.link_label, "warn" if state == LinkState.RETRYING else "")
        self.state_label.setText(text)
        self.connect_btn.setText("DISCONNECT" if self.wanted else "CONNECT")
        self.connect_btn.setChecked(self.wanted)

    # ---------------------------------------------------------------- the 10 Hz drain

    def _drain(self) -> None:
        instances: list[FrameInstance] = []
        events = []
        if self.client is not None:
            events = self.client.take_events()
            for event in events:
                if event.state == LinkState.LIVE:
                    self.store.new_connection()
                if self.wanted or event.state == LinkState.OFFLINE:
                    self._link = event
            instances = self.client.drain()
            dropped = self.client.take_dropped()
            if dropped:
                self.log.error("gui", f"fell behind: dropped {dropped:,} frames from the intake queue")
        self.ingest(instances)
        if events or instances or self._link.state == LinkState.RETRYING:
            self._render_link()
        self.log_strip.append(self.log.drain())
        self._update_empty()

    def ingest(self, instances: list[FrameInstance]) -> None:
        result = self.store.ingest(instances) if instances else None
        if result is not None:
            if result.duplicates:
                self.log.info("store", f"dropped {result.duplicates} frames resent by can-bridge's snapshot")
            if result.new_ids:
                self._on_new_frames(result.new_ids)
            for fid in result.changed_ids & self.histories.keys():
                self.histories[fid].refresh()
        self.model.refresh(result)
        self._update_rate(len(instances))

    def _on_new_frames(self, ids: list[int]) -> None:
        known = self.dbc.by_id if self.dbc else {}
        for fid in ids:
            if fid not in known:
                state = self.store.get(fid)
                self.checklist.add_item(ChecklistItem(fid, state.name, format_id(fid), NOT_IN_DBC_GROUP))
        self.checklist.set_seen(ids)
        self._update_seen()

    def _update_rate(self, n: int) -> None:
        now = time.monotonic()
        self._fps_window.append((now, n))
        while self._fps_window and self._fps_window[0][0] < now - 1.0:
            self._fps_window.popleft()
        fps = sum(c for _, c in self._fps_window)
        total = sum(s.count for s in map(self.store.get, self.store.order))
        self.rate_label.setText(f"{fps:,} fps · {total:,} frames")

    def _update_seen(self) -> None:
        total = len(self.dbc.frames) if self.dbc else 0
        self.seen_label.setText(f"{len(self.store):,} / {total:,} frames seen")

    # ---------------------------------------------------------------- filter, expansion, history

    def _current_filter(self) -> FrameFilter:
        return FrameFilter(self.filter_edit.text(), frozenset(self.checklist.hidden()))

    def _apply_filter(self) -> None:
        f = self._current_filter()
        self.model.set_filter(f)
        text_only = FrameFilter(f.text)

        def visible(fid: int, name: str) -> bool:
            state = self.store.get(fid)
            signals = [s.name for s in state.latest.signals] if state else []
            return text_only.match(fid, name, signals) is not None

        self.checklist.apply_search(visible)
        self._update_empty()

    def _on_expansion(self, index: QModelIndex, expanded: bool) -> None:
        if self._applying_expansion or self.model.filter.active:
            return
        fid = self.model.frame_id(index)
        if fid is None:
            return
        (self.expanded.add if expanded else self.expanded.discard)(fid)

    def _apply_expansion(self) -> None:
        self._applying_expansion = True
        forced = self.model.forced_expanded()
        for row, fid in enumerate(self.model.visible_ids()):
            index = self.model.index(row, 0)
            want = fid in forced or (fid in self.expanded and not self.model.filter.active)
            if self.tree.isExpanded(index) != want:
                self.tree.setExpanded(index, want)
        self._applying_expansion = False

    def _on_rows_inserted(self, parent: QModelIndex, first: int, last: int) -> None:
        if not parent.isValid():
            self._apply_expansion()

    def _expand_all(self, expand: bool) -> None:
        ids = self.model.visible_ids()
        if not self.model.filter.active:
            if expand:
                self.expanded.update(ids)
            else:
                self.expanded.difference_update(ids)
        self._applying_expansion = True
        (self.tree.expandAll if expand else self.tree.collapseAll)()
        self._applying_expansion = False

    def _open_history_at(self, index: QModelIndex) -> None:
        if not index.isValid():
            return
        if index.parent().isValid():  # a signal row opens its frame
            index = index.parent()
        fid = self.model.frame_id(index.siblingAtColumn(0))
        if fid is not None:
            self.open_history(fid)

    def open_history(self, fid: int) -> HistoryWindow:
        window = self.histories.get(fid)
        if window is None:
            sender = self.dbc.by_id[fid].sender if self.dbc and fid in self.dbc.by_id else None
            window = HistoryWindow(self.store, fid, sender, self)
            window.closed.connect(self._on_history_closed)
            self.histories[fid] = window
        window.show()
        window.raise_()
        window.activateWindow()
        return window

    def _on_history_closed(self, fid: int) -> None:
        window = self.histories.pop(fid, None)
        if window is not None:
            window.deleteLater()

    def clear_frames(self) -> None:
        self.store.clear()
        self.checklist.clear_seen()
        self.model.rebuild()
        for window in self.histories.values():
            window.refresh()
        self._update_seen()
        self.show_status("info", "cleared received frames")

    # ---------------------------------------------------------------- DBC

    def load_dbc(self, path: Path | None) -> None:
        if path is None:
            self.log.error("dbc", "no DBC found: use OPEN… to choose can-db/CAN_DB.dbc")
            self.show_status("error", "no DBC found: use OPEN… to choose can-db/CAN_DB.dbc")
            return
        try:
            dbc = load_dbc(Path(path))
        except DbcError as e:
            self.log.error("dbc", str(e))
            self.show_status("error", str(e))
            return
        for number, line in dbc.skipped:
            self.log.warn("dbc", f"{dbc.path.name}:{number}: cannot parse {line!r}")
        hidden = self.checklist.hidden()
        self.dbc = dbc
        self.dbc_label.setText(dbc.path.name)
        self.dbc_label.setToolTip(str(dbc.path))
        self.store.set_known({f.frame_id: f.name for f in dbc.frames})
        self.model.senders = {f.frame_id: f.sender for f in dbc.frames}
        items = [ChecklistItem(f.frame_id, f.name, format_id(f.frame_id), f.group) for f in dbc.frames]
        items += [
            ChecklistItem(fid, self.store.get(fid).name, format_id(fid), NOT_IN_DBC_GROUP)
            for fid in self.store.order if fid not in dbc.by_id
        ]
        self.checklist.set_items(items, hidden)
        self.checklist.set_seen(self.store.order)
        self._apply_filter()
        self._update_seen()
        self.log.info("dbc", f"loaded {dbc.path}: {len(dbc.frames)} frames")
        self.show_status("info", f"loaded {dbc.path.name}: {len(dbc.frames)} frames")
        self._restart_if_connected()

    def _open_dbc(self) -> None:
        start = str(self.dbc.path.parent) if self.dbc else ""
        path, _ = QFileDialog.getOpenFileName(self, "Open DBC", start, "DBC files (*.dbc);;All files (*)")
        if path:
            self.load_dbc(Path(path))

    # ---------------------------------------------------------------- settings, status, session

    def _open_settings(self) -> None:
        dialog = SettingsDialog(current_theme(), self.store.depth, self)
        if dialog.exec():
            self.apply_settings(*dialog.result_values())

    def apply_settings(self, theme: Theme, depth: int) -> None:
        self.apply_theme(theme)
        if depth != self.store.depth:
            self.store.set_depth(depth)
            for window in self.histories.values():
                window.refresh()
        self._save_settings()

    def _save_settings(self) -> None:
        s = self.settings
        s.setValue("historyDepth", self.store.depth)
        theme = current_theme()
        s.setValue("phosphor", theme.phosphor)
        s.setValue("crt", theme.crt)
        s.sync()

    def apply_theme(self, theme: Theme) -> None:
        apply_theme(QApplication.instance(), theme)
        self.overlay.set_enabled(theme.crt)
        glow(self.state_label)
        self.settings_btn.setIcon(icon("cog"))
        self.log_strip.refresh_theme()
        self.checklist.refresh_theme()
        self.model.refresh_theme()
        for window in self.histories.values():
            window.refresh_theme()
        self.tree.viewport().update()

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
        self.server_edit.setText(str(s.value("server", DEFAULT_SERVER)))
        stored = s.value("dbcPath", "")
        path = Path(stored) if stored and Path(stored).is_file() else (
            find_repo_dbc(Path.cwd()) or find_repo_dbc(Path(__file__))
        )
        self.load_dbc(path)
        column = int(s.value("sortColumn", -1))
        order = Qt.SortOrder(int(s.value("sortOrder", 0)))
        self.tree.header().setSortIndicator(column, order)
        self.log_strip.restore_state(s)

    def closeEvent(self, event) -> None:
        if self.client is not None:
            self.client.stop()
        s = self.settings
        s.setValue("geometry", self.saveGeometry())
        s.setValue("server", self.server_edit.text().strip())
        if self.dbc is not None:  # a DBC that failed to load keeps the stored path for the next start
            s.setValue("dbcPath", str(self.dbc.path))
        s.setValue("hiddenIds", _ids_to_text(self.checklist.hidden()))
        s.setValue("expandedIds", _ids_to_text(self.expanded))
        column, order = self.model.sort_state
        s.setValue("sortColumn", column)
        s.setValue("sortOrder", order.value)
        self._save_settings()
        self.log_strip.save_state(s)
        self.log_strip.window.close()
        for window in list(self.histories.values()):
            window.close()
        s.sync()
        super().closeEvent(event)
