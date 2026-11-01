"""Entry point: `uv run canbus-viewer`."""

from __future__ import annotations

import sys

from PySide6.QtCore import QSettings
from PySide6.QtWidgets import QApplication

from canbus_viewer.gui.theme import DEFAULT_PHOSPHOR, Theme, apply_theme, load_fonts


def theme_from_settings(settings: QSettings) -> Theme:
    crt = settings.value("crt", True)
    return Theme(
        phosphor=str(settings.value("phosphor", DEFAULT_PHOSPHOR)),
        crt=crt if isinstance(crt, bool) else str(crt).lower() == "true",
    )


def main() -> int:
    app = QApplication(sys.argv)
    app.setApplicationName("canbus-viewer")
    app.setOrganizationName("ekoenergia")
    settings = QSettings("ekoenergia", "canbus-viewer")
    load_fonts()
    apply_theme(app, theme_from_settings(settings))

    from canbus_viewer.gui.main_window import MainWindow

    window = MainWindow(settings)
    window.show()
    return app.exec()


if __name__ == "__main__":
    sys.exit(main())
