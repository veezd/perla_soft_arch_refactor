"""Render the main window offscreen to a PNG so agents can look at the UI.

uv run python -m canbus_mock.gui.snapshot OUT.png [--mode replay|generator] [--recording PATH] [--phosphor HEX]
"""

from __future__ import annotations

import argparse
import os
import sys
import tempfile
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("out", type=Path)
    parser.add_argument("--mode", choices=("replay", "generator"), default="replay")
    parser.add_argument("--recording", type=Path)
    parser.add_argument("--phosphor")
    parser.add_argument("--no-crt", action="store_true")
    parser.add_argument("--select", help="comma-separated generator frames to select")
    args = parser.parse_args()

    os.environ["QT_QPA_PLATFORM"] = "offscreen"
    from PySide6.QtCore import QSettings
    from PySide6.QtWidgets import QApplication

    from canbus_mock.gui.theme import DEFAULT_PHOSPHOR, Theme, apply_theme, load_fonts

    app = QApplication(sys.argv)
    load_fonts()
    apply_theme(app, Theme(args.phosphor or DEFAULT_PHOSPHOR, not args.no_crt))
    settings = QSettings(str(Path(tempfile.mkdtemp()) / "snapshot.ini"), QSettings.Format.IniFormat)

    from canbus_mock.gui.main_window import MainWindow

    window = MainWindow(settings)
    window.resize(*(int(v) for v in os.environ.get("SNAP_SIZE", "1440x900").split("x")))
    window._switch_mode(0 if args.mode == "replay" else 1)
    if args.recording and hasattr(window.replay, "load"):
        window.replay.load(args.recording, sync=True)
    if args.select and hasattr(window.generator, "select"):
        window.generator.select(args.select.split(","))
    window.show()
    for _ in range(5):
        app.processEvents()
    window.grab().save(str(args.out))
    print(args.out)
    return 0


if __name__ == "__main__":
    sys.exit(main())
