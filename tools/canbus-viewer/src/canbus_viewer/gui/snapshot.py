"""Render the main window offscreen to a PNG so agents can look at the UI.

uv run python -m canbus_viewer.gui.snapshot OUT.png [--demo] [--expand N] [--filter TEXT] [--history NAME]
                                                    [--log] [--phosphor HEX] [--no-crt]

--demo fills the window with synthetic frames (same generator as the devserver). --history and
--log also write OUT-history.png / OUT-log.png. SNAP_SIZE=WxH sets the window size.
"""

from __future__ import annotations

import argparse
import os
import random
import sys
import tempfile
import time
from pathlib import Path


def demo_instances(dbc_path: Path, frames_used: int = 70, seconds: float = 3.0):
    from canbus_viewer.core.frames import FrameInstance, Signal, Source
    from canbus_viewer.devserver import DEVICE_NODE, read_dbc

    random.seed(7)
    frames = read_dbc(dbc_path)[:frames_used]
    now = time.time_ns()
    out = []
    for k, frame in enumerate(frames):
        period = (10, 20, 50, 100, 100, 200, 500, 1000)[k % 8] / 1000
        n = max(1, int(seconds / period))
        start = now - int(seconds * 1e9) - (k % 9 == 4) * 40 * 10**9  # a few frames went quiet a while ago
        for i in range(n):
            signals = []
            for sig in frame.signals:
                sig.step()
                signals.append(Signal(sig.name, sig.value, sig.unit, sig.labels.get(int(sig.value), "")))
            source = Source.TX if frame.sender == DEVICE_NODE else Source.RX
            out.append(FrameInstance(frame.frame_id, frame.name, source, start + int(i * period * 1e9),
                                     random.randbytes(frame.dlc), tuple(signals)))
    out.sort(key=lambda inst: inst.timestamp_ns)
    return out


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("out", type=Path)
    parser.add_argument("--demo", action="store_true")
    parser.add_argument("--expand", type=int, default=0, help="expand the first N frames")
    parser.add_argument("--filter")
    parser.add_argument("--history", help="frame name whose History window to render")
    parser.add_argument("--log", action="store_true")
    parser.add_argument("--phosphor")
    parser.add_argument("--no-crt", action="store_true")
    args = parser.parse_args()

    os.environ["QT_QPA_PLATFORM"] = "offscreen"
    from PySide6.QtCore import QSettings
    from PySide6.QtWidgets import QApplication

    from canbus_viewer.gui.theme import DEFAULT_PHOSPHOR, Theme, apply_theme, load_fonts

    app = QApplication(sys.argv)
    load_fonts()
    apply_theme(app, Theme(args.phosphor or DEFAULT_PHOSPHOR, not args.no_crt))
    settings = QSettings(str(Path(tempfile.mkdtemp()) / "snapshot.ini"), QSettings.Format.IniFormat)

    from canbus_viewer.gui.main_window import MainWindow

    window = MainWindow(settings, interactive=False)
    window.resize(*(int(v) for v in os.environ.get("SNAP_SIZE", "1440x900").split("x")))
    if args.demo and window.dbc is not None:
        instances = demo_instances(window.dbc.path)
        for i in range(0, len(instances), 500):
            window.ingest(instances[i : i + 500])
        window.log.warn("client", "stream to localhost:50051 failed (UNAVAILABLE: can-bridge is shutting down); retrying in 0.5 s")
        window.log.info("client", "connected to localhost:50051")
        window.log_strip.append(window.log.drain())
    if args.filter:
        window.filter_edit.setText(args.filter)
    if args.expand:
        for row in range(min(args.expand, window.model.rowCount())):
            window.tree.setExpanded(window.model.index(row, 0), True)
    window.show()
    for _ in range(5):
        app.processEvents()
    window.grab().save(str(args.out))
    print(args.out)

    if args.history:
        fid = next((f for f in window.store.order if window.store.get(f).name == args.history), None)
        if fid is None:
            print(f"no received frame named {args.history}", file=sys.stderr)
        else:
            hw = window.open_history(fid)
            for _ in range(5):
                app.processEvents()
            path = args.out.with_name(f"{args.out.stem}-history.png")
            hw.grab().save(str(path))
            print(path)
    if args.log:
        window.log_strip.show_window()
        for _ in range(5):
            app.processEvents()
        path = args.out.with_name(f"{args.out.stem}-log.png")
        window.log_strip.window.grab().save(str(path))
        print(path)
    return 0


if __name__ == "__main__":
    sys.exit(main())
