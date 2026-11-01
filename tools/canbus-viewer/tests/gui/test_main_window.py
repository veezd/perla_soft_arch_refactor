"""Smoke tests of the GUI wiring, offscreen, against the in-process fake can-bridge."""

import os
import time

import pytest

os.environ.setdefault("QT_QPA_PLATFORM", "offscreen")

from PySide6.QtCore import QSettings, Qt  # noqa: E402
from PySide6.QtWidgets import QApplication  # noqa: E402

from canbus_viewer.core.client import LinkState  # noqa: E402
from canbus_viewer.core.log import Level  # noqa: E402
from canbus_viewer.core.stubs import StubsError  # noqa: E402
from tests.fakes import FakeBridge, frame_response  # noqa: E402

DASHBOARD = 0x3E1  # Dashboard_Control in can-db/CAN_DB.dbc


@pytest.fixture(scope="session")
def qapp():
    from canbus_viewer.gui.theme import Theme, apply_theme, load_fonts

    app = QApplication.instance() or QApplication([])
    load_fonts()
    apply_theme(app, Theme(crt=False))
    return app


@pytest.fixture
def make_window(qapp, tmp_path):
    from canbus_viewer.gui.main_window import MainWindow

    windows = []

    def make(loader):
        settings = QSettings(str(tmp_path / "s.ini"), QSettings.Format.IniFormat)
        w = MainWindow(settings, stubs_loader=loader, interactive=False)
        windows.append(w)
        return w

    yield make
    for w in windows:
        w.close()


def pump(qapp, cond, timeout=5.0):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        qapp.processEvents()
        if cond():
            return True
        time.sleep(0.02)
    return False


def test_connects_and_shows_frames_with_signals(qapp, stubs, make_window):
    bridge = FakeBridge(stubs)
    bridge.outbox.append(frame_response(stubs.pb2, DASHBOARD, nanos=1))
    bridge.outbox.append(frame_response(stubs.pb2, DASHBOARD, nanos=2))
    w = make_window(lambda: stubs)
    w.server_edit.setText(bridge.address)
    w.connect_bridge()
    assert pump(qapp, lambda: w.model.rowCount() == 1 and w.store.get(DASHBOARD).count == 2)
    assert w._link.state == LinkState.LIVE
    assert "DISCONNECT" == w.connect_btn.text()
    assert len(bridge.requests[0].add.ids) == len(w.dbc.frames)
    frame = w.model.index(0, 0)
    assert w.model.data(frame) == "Dashboard_Control"
    assert w.model.data(w.model.index(0, 4)) == "2"
    assert w.model.rowCount(frame) == 2
    assert w.model.data(w.model.index(0, 2, frame)) == "P"
    assert w.model.data(w.model.index(1, 3, frame)) == "km/h"
    assert w.seen_label.text().startswith("1 /")
    assert not w.empty_label.isVisible()

    history = w.open_history(DASHBOARD)
    assert history.model.rowCount() == 2
    assert history.model.data(history.model.index(0, 0)) == "2"  # newest on top
    assert history.model.data(history.model.index(0, 3)) == "RX"

    w.disconnect_bridge()
    assert w._link.state == LinkState.OFFLINE and w.connect_btn.text() == "CONNECT"
    bridge.stop()


def instance(frame_id, name, ts, signals=(("Speed", 1.0, "km/h", ""),)):
    from canbus_viewer.core.frames import FrameInstance, Signal, Source

    return FrameInstance(frame_id, name, Source.RX, ts, b"\x00", tuple(Signal(*s) for s in signals))


def test_filter_text_and_ticks_hide_frames(stubs, make_window):
    w = make_window(lambda: stubs)
    now = time.time_ns()
    w.ingest([
        instance(DASHBOARD, "Dashboard_Control", now, (("PRND", 0.0, "", "P"), ("Speed", 3.0, "km/h", ""))),
        instance(0x41, "Pedals_JTSN_WORKS", now, (("Steering", 1.0, "deg", ""),)),
    ])
    assert w.model.visible_ids() == [DASHBOARD, 0x41]
    w.filter_edit.setText("0x3e1")
    assert w.model.visible_ids() == [DASHBOARD]
    w.filter_edit.setText("prnd")
    assert w.model.visible_ids() == [DASHBOARD]
    frame = w.model.index(0, 0)
    assert w.model.rowCount(frame) == 1 and w.tree.isExpanded(frame)
    w.filter_edit.setText("")
    assert not w.tree.isExpanded(w.model.index(0, 0))
    w.checklist.tree.findItems("Pedals_JTSN_WORKS", Qt.MatchFlag.MatchRecursive)[0].setCheckState(0, Qt.CheckState.Unchecked)
    assert w.model.visible_ids() == [DASHBOARD]


def test_unknown_frame_is_listed_and_warned(stubs, make_window):
    w = make_window(lambda: stubs)
    w.ingest([instance(0x123, "Mystery", time.time_ns())])
    assert w.checklist.tree.findItems("Mystery", Qt.MatchFlag.MatchRecursive)
    assert any("not in the DBC" in e.message for e in w.log.entries() if e.level == Level.WARN)


def test_sort_cycles_back_to_arrival_order(stubs, make_window):
    w = make_window(lambda: stubs)
    now = time.time_ns()
    w.ingest([instance(DASHBOARD, "Dashboard_Control", now), instance(0x41, "Pedals_JTSN_WORKS", now)])
    header = w.tree.header()
    header.setSortIndicator(1, Qt.SortOrder.AscendingOrder)  # ID
    assert w.model.visible_ids() == [0x41, DASHBOARD]
    header.setSortIndicator(-1, Qt.SortOrder.AscendingOrder)
    assert w.model.visible_ids() == [DASHBOARD, 0x41]


def test_missing_stubs_are_reported_and_connect_retries(qapp, stubs, make_window):
    calls = []

    def loader():
        calls.append(1)
        if len(calls) == 1:
            raise StubsError("gRPC stubs not found. Run scripts/generate.sh")
        return stubs

    w = make_window(loader)
    assert w.stubs is None
    assert any(e.level == Level.ERROR and "generate.sh" in e.message for e in w.log.entries())
    qapp.processEvents()
    w._update_empty()
    assert "generate.sh" in w.empty_label.text()
    bridge = FakeBridge(stubs)
    w.server_edit.setText(bridge.address)
    w.connect_bridge()
    assert w.stubs is stubs and w.wanted
    w.disconnect_bridge()
    bridge.stop()


def test_history_oldest_row_compares_with_the_instance_before_the_window(stubs, make_window):
    w = make_window(lambda: stubs)
    w.store.set_depth(2)
    w.ingest([instance(DASHBOARD, "Dashboard_Control", 1_000_000 * i, (("Speed", float(i), "km/h", ""),)) for i in range(3)])
    history = w.open_history(DASHBOARD)
    oldest = history.model.rowCount() - 1
    assert history.model.data(history.model.index(oldest, 0)) == "2"
    assert history.model.data(history.model.index(oldest, 2)) == "1.000"  # Δt to #1, which is no longer shown
    assert history.model.data(history.model.index(oldest, 6), Qt.ItemDataRole.BackgroundRole) is not None


def test_history_keeps_the_selected_instance_selected_while_live(stubs, make_window):
    w = make_window(lambda: stubs)
    w.ingest([instance(DASHBOARD, "Dashboard_Control", 1_000_000 * i) for i in range(3)])
    history = w.open_history(DASHBOARD)
    history.view.selectRow(1)  # instance #2
    w.ingest([instance(DASHBOARD, "Dashboard_Control", 1_000_000 * 3)])
    rows = [i.row() for i in history.view.selectionModel().selectedRows()]
    assert [history.model.data(history.model.index(r, 0)) for r in rows] == ["2"]


def test_filter_clear_button_fits_inside_the_field(qapp, stubs, make_window):
    from PySide6.QtWidgets import QToolButton

    w = make_window(lambda: stubs)
    w.show()
    w.filter_edit.setText("x")
    qapp.processEvents()
    buttons = [b for b in w.filter_edit.findChildren(QToolButton) if b.isVisible()]
    assert buttons and all(w.filter_edit.rect().contains(b.geometry()) for b in buttons)


def test_link_lamp_shows_live_on_an_idle_stream(qapp, stubs, make_window):
    bridge = FakeBridge(stubs)
    w = make_window(lambda: stubs)
    w.server_edit.setText(bridge.address)
    w.connect_bridge()
    assert pump(qapp, lambda: "LIVE" in w.link_label.text())
    assert "LIVE" in w.state_label.text()
    w.disconnect_bridge()
    bridge.stop()


def test_failed_dbc_load_keeps_the_stored_ticks_and_path(qapp, stubs, make_window, tmp_path):
    empty = tmp_path / "empty.dbc"
    empty.write_text("")
    s = QSettings(str(tmp_path / "s.ini"), QSettings.Format.IniFormat)
    s.setValue("dbcPath", str(empty))
    s.setValue("hiddenIds", "41,3E1")
    s.sync()
    w = make_window(lambda: stubs)
    assert w.dbc is None
    w.close()
    s = QSettings(str(tmp_path / "s.ini"), QSettings.Format.IniFormat)
    assert s.value("dbcPath") == str(empty)
    assert s.value("hiddenIds") == "41,3E1"


def test_unticked_frame_not_in_dbc_stays_unticked_across_sessions(qapp, stubs, make_window, tmp_path):
    s = QSettings(str(tmp_path / "s.ini"), QSettings.Format.IniFormat)
    s.setValue("hiddenIds", "7AB")
    s.sync()
    w = make_window(lambda: stubs)
    assert 0x7AB in w.checklist.hidden()  # remembered even before the frame shows up
    w.ingest([instance(0x7AB, "Mystery", time.time_ns())])
    assert 0x7AB in w.checklist.hidden()
    assert 0x7AB not in w.model.visible_ids()


def test_signal_filter_follows_a_frame_whose_signals_change(stubs, make_window):
    w = make_window(lambda: stubs)
    w.filter_edit.setText("cell1")
    mux = ("Mux", 0.0, "", "")
    w.ingest([instance(0x7AC, "BMS_Cells", 1, (mux, ("Cell9", 3.3, "V", "")))])
    assert w.model.visible_ids() == []
    w.ingest([instance(0x7AC, "BMS_Cells", 2, (mux, ("Cell1", 3.3, "V", "")))])
    assert w.model.visible_ids() == [0x7AC]
    frame = w.model.index(0, 0)
    assert w.model.rowCount(frame) == 1 and w.tree.isExpanded(frame)
    w.ingest([instance(0x7AC, "BMS_Cells", 3, (mux, ("Cell9", 3.3, "V", "")))])
    assert w.model.visible_ids() == []


def test_settings_are_saved_when_applied(stubs, make_window, tmp_path):
    from canbus_viewer.gui.theme import Theme

    w = make_window(lambda: stubs)
    w.apply_settings(Theme("#33ff66", False), 25)
    s = QSettings(str(tmp_path / "s.ini"), QSettings.Format.IniFormat)
    assert (s.value("phosphor"), str(s.value("crt")).lower(), int(s.value("historyDepth"))) == ("#33ff66", "false", 25)
    w.apply_settings(Theme(crt=False), 10)  # the qapp fixture's theme, for the tests that follow
