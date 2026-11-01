"""Monochrome phosphor theme: every colour in the UI derives from BACKGROUND and one phosphor colour."""

from __future__ import annotations

import tempfile
from dataclasses import dataclass
from pathlib import Path

from PySide6.QtCore import QLocale, QTimer
from PySide6.QtGui import QAction, QColor, QFont, QFontDatabase, QIcon, QPalette
from PySide6.QtWidgets import QApplication, QGraphicsDropShadowEffect, QLineEdit, QWidget

BACKGROUND = "#0a0a0a"
PRESETS = {"Off-white": "#d6d3c4", "P1 green": "#33ff66", "P3 amber": "#ffb000"}
DEFAULT_PHOSPHOR = PRESETS["Off-white"]
FONT_DIR = Path(__file__).parent / "resources" / "fonts"

# Shade levels: 0.0 = background, 1.0 = full phosphor.
TEXT = 1.0
DIM = 0.62
DISABLED = 0.38
BORDER = 0.28
WARN_BG = 0.35
SELECTION = 0.25  # item-view selection: a bar, not reverse video, which means warn/error/changed
HOVER = 0.12
GRID = 0.09
PANEL = 0.05
FIELD = 0.025


@dataclass(frozen=True)
class Theme:
    phosphor: str = DEFAULT_PHOSPHOR
    crt: bool = True


_current = Theme()
_font_family = "IBM Plex Mono"


def current_theme() -> Theme:
    return _current


def shade(theme: Theme, level: float) -> QColor:
    bg, fg = QColor(BACKGROUND), QColor(theme.phosphor)
    mix = lambda a, b: round(a + (b - a) * level)  # noqa: E731
    return QColor(mix(bg.red(), fg.red()), mix(bg.green(), fg.green()), mix(bg.blue(), fg.blue()))


def state_colors(state: str, theme: Theme | None = None) -> tuple[QColor, QColor] | None:
    """(background, foreground) for a warn/error cell, for item models that cannot use QSS."""
    theme = theme or _current
    if state == "error":
        return shade(theme, TEXT), QColor(BACKGROUND)
    if state == "warn":
        return shade(theme, WARN_BG), QColor(BACKGROUND)
    return None


def load_fonts() -> str:
    global _font_family
    for ttf in sorted(FONT_DIR.glob("*.ttf")):
        font_id = QFontDatabase.addApplicationFont(str(ttf))
        if font_id >= 0:
            _font_family = QFontDatabase.applicationFontFamilies(font_id)[0]
    return _font_family


def apply_theme(app: QApplication, theme: Theme) -> None:
    global _current
    _current = theme
    QLocale.setDefault(QLocale.c())  # decimal point everywhere, matching what validation parses
    font = QFont(_font_family, 9)
    font.setStyleHint(QFont.StyleHint.Monospace)
    font.setPixelSize(12)
    app.setFont(font)
    app.setPalette(_palette(theme))
    app.setStyleSheet(build_qss(theme))
    for widget in app.allWidgets():
        if isinstance(widget, QLineEdit) and widget.isClearButtonEnabled():
            enable_clear_button(widget)


def set_state(widget: QWidget, state: str) -> None:
    """Mark a widget '', 'warn' or 'error' and re-polish so the QSS state rules apply."""
    if widget.property("state") == state:
        return
    widget.setProperty("state", state)
    widget.style().unpolish(widget)
    widget.style().polish(widget)
    widget.update()


def blink(widget: QWidget, times: int = 3, interval_ms: int = 120) -> None:
    """Flash the error state, ending on 'error'."""
    steps = [("" if i % 2 else "error") for i in range(times * 2 - 1)]
    for i, state in enumerate(steps):
        QTimer.singleShot(i * interval_ms, widget, lambda s=state: set_state(widget, s))


def enable_clear_button(edit: QLineEdit) -> None:
    """Qt's clear button with a phosphor-coloured cross instead of the platform's colour icon."""
    edit.setClearButtonEnabled(True)
    action = edit.findChild(QAction, "_q_qlineeditclearaction")
    if action is not None:
        action.setIcon(icon("clear"))


def glow(widget: QWidget, theme: Theme | None = None) -> None:
    """Soft phosphor glow; reserved for the few big readouts."""
    theme = theme or _current
    if not theme.crt:
        widget.setGraphicsEffect(None)
        return
    effect = QGraphicsDropShadowEffect(widget)
    color = QColor(theme.phosphor)
    color.setAlpha(150)
    effect.setColor(color)
    effect.setBlurRadius(14)
    effect.setOffset(0, 0)
    widget.setGraphicsEffect(effect)


def _palette(theme: Theme) -> QPalette:
    p = QPalette()
    bg, text = QColor(BACKGROUND), shade(theme, TEXT)
    roles = {
        QPalette.ColorRole.Window: bg,
        QPalette.ColorRole.WindowText: text,
        QPalette.ColorRole.Base: shade(theme, FIELD),
        QPalette.ColorRole.AlternateBase: shade(theme, PANEL),
        QPalette.ColorRole.Text: text,
        QPalette.ColorRole.Button: shade(theme, PANEL),
        QPalette.ColorRole.ButtonText: text,
        QPalette.ColorRole.Highlight: text,
        QPalette.ColorRole.HighlightedText: bg,
        QPalette.ColorRole.ToolTipBase: bg,
        QPalette.ColorRole.ToolTipText: text,
        QPalette.ColorRole.PlaceholderText: shade(theme, DISABLED),
        QPalette.ColorRole.Link: text,
    }
    for role, color in roles.items():
        p.setColor(role, color)
    for role in (QPalette.ColorRole.WindowText, QPalette.ColorRole.Text, QPalette.ColorRole.ButtonText):
        p.setColor(QPalette.ColorGroup.Disabled, role, shade(theme, DISABLED))
    return p


_ICON_DIR = Path(tempfile.mkdtemp(prefix="canbus-viewer-theme-"))


def _icon(name: str, svg: str, color: QColor) -> str:
    path = _ICON_DIR / f"{name}-{color.name()[1:]}.svg"
    if not path.exists():
        path.write_text(svg.replace("COLOR", color.name()))
    return path.as_posix()


_ICONS = {
    # Plex Mono has no cog glyph, so the settings icon is drawn here in the phosphor colour.
    "cog": (
        '<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><g fill="COLOR">'
        + "".join(f'<rect x="6.75" y="0.5" width="2.5" height="4" transform="rotate({a} 8 8)"/>' for a in range(0, 360, 45))
        + '<circle cx="8" cy="8" r="5"/></g><circle cx="8" cy="8" r="2.1" fill="' + BACKGROUND + '"/></svg>'
    ),
    "clear": (
        '<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">'
        '<path d="M4.5 4.5l7 7M11.5 4.5l-7 7" stroke="COLOR" stroke-width="1.5"/></svg>'
    ),
}


def icon(name: str, theme: Theme | None = None) -> QIcon:
    return QIcon(_icon(name, _ICONS[name], shade(theme or _current, TEXT)))


def build_qss(theme: Theme) -> str:
    c = {k: shade(theme, v).name() for k, v in {
        "text": TEXT, "dim": DIM, "disabled": DISABLED, "border": BORDER, "warn": WARN_BG, "selection": SELECTION,
        "hover": HOVER, "grid": GRID, "panel": PANEL, "field": FIELD,
    }.items()}
    c["bg"] = BACKGROUND
    arrow_down = _icon("down", '<svg xmlns="http://www.w3.org/2000/svg" width="8" height="5"><path d="M0 0h8L4 5z" fill="COLOR"/></svg>', shade(theme, DIM))
    arrow_up = _icon("up", '<svg xmlns="http://www.w3.org/2000/svg" width="8" height="5"><path d="M0 5h8L4 0z" fill="COLOR"/></svg>', shade(theme, DIM))
    branch_closed = _icon("branch-closed", '<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><path d="M6 4.5v7l4.5-3.5z" fill="COLOR"/></svg>', shade(theme, DIM))
    branch_open = _icon("branch-open", '<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><path d="M4.5 6h7l-3.5 4.5z" fill="COLOR"/></svg>', shade(theme, DIM))
    return f"""
* {{ outline: 0; }}
QWidget {{ background: {c['bg']}; color: {c['text']}; selection-background-color: {c['text']}; selection-color: {c['bg']}; }}
QWidget:disabled {{ color: {c['disabled']}; }}
QMainWindow::separator {{ background: {c['border']}; width: 1px; height: 1px; }}

QLabel {{ background: transparent; }}
QLabel[role="section"] {{ color: {c['dim']}; font-weight: 500; font-size: 11px; letter-spacing: 1px; padding: 10px 0 4px 0; }}
QLabel[role="dim"] {{ color: {c['dim']}; }}
QLabel[role="readout"] {{ font-size: 22px; font-weight: 500; }}
QLabel[role="hint"] {{ color: {c['dim']}; font-size: 11px; }}
QFrame[role="panel"] {{ background: {c['panel']}; border-right: 1px solid {c['border']}; }}
QFrame[role="panel"] QLabel, QFrame[role="panel"] QCheckBox, QFrame[role="panel"] QRadioButton {{ background: transparent; }}
QFrame[role="rule"] {{ background: {c['border']}; max-height: 1px; min-height: 1px; border: none; }}

QToolBar {{ background: {c['panel']}; border: none; border-bottom: 1px solid {c['border']}; padding: 4px 6px; spacing: 3px; }}
QToolBar QLabel {{ color: {c['dim']}; padding: 0 1px 0 4px; }}
QToolBar::separator {{ background: {c['border']}; width: 1px; margin: 4px 5px; }}
QToolBar QToolButton {{ padding: 3px 7px; }}
QToolBar QToolButton[role="segment"] {{ padding: 3px 9px; }}

QPushButton, QToolButton {{ background: transparent; color: {c['text']}; border: 1px solid {c['border']}; padding: 4px 10px; min-height: 18px; }}
QPushButton:hover, QToolButton:hover {{ background: {c['hover']}; border-color: {c['dim']}; }}
QPushButton:pressed, QToolButton:pressed, QPushButton:checked, QToolButton:checked {{ background: {c['text']}; color: {c['bg']}; border-color: {c['text']}; }}
QPushButton:disabled, QToolButton:disabled {{ color: {c['disabled']}; border-color: {c['grid']}; background: transparent; }}
QPushButton:focus, QToolButton:focus {{ border-color: {c['text']}; }}
QPushButton[role="primary"] {{ border-color: {c['text']}; font-weight: 500; }}
QToolButton[role="segment"] {{ padding: 4px 14px; font-weight: 500; }}

QLineEdit, QSpinBox, QDoubleSpinBox, QComboBox, QTimeEdit {{ background: {c['field']}; color: {c['text']}; border: 1px solid {c['border']}; padding: 3px 6px; min-height: 18px; }}
QLineEdit:focus, QSpinBox:focus, QDoubleSpinBox:focus, QComboBox:focus {{ border-color: {c['text']}; }}
QLineEdit QToolButton, QLineEdit QToolButton:hover, QLineEdit QToolButton:pressed {{ background: transparent; border: none; padding: 0; margin: 0; min-height: 0; min-width: 0; }}
QLineEdit:disabled, QSpinBox:disabled, QDoubleSpinBox:disabled, QComboBox:disabled {{ color: {c['disabled']}; border-color: {c['grid']}; }}
QComboBox::drop-down {{ border: none; border-left: 1px solid {c['border']}; width: 18px; }}
QComboBox::down-arrow {{ image: url({arrow_down}); }}
QComboBox QAbstractItemView {{ background: {c['panel']}; border: 1px solid {c['text']}; selection-background-color: {c['text']}; selection-color: {c['bg']}; }}
QSpinBox::up-button, QDoubleSpinBox::up-button, QSpinBox::down-button, QDoubleSpinBox::down-button {{ border: none; border-left: 1px solid {c['border']}; width: 16px; background: transparent; }}
QSpinBox::up-arrow, QDoubleSpinBox::up-arrow {{ image: url({arrow_up}); }}
QSpinBox::down-arrow, QDoubleSpinBox::down-arrow {{ image: url({arrow_down}); }}

QCheckBox, QRadioButton {{ spacing: 8px; background: transparent; }}
QCheckBox::indicator, QRadioButton::indicator, QTreeView::indicator, QTableView::indicator {{ width: 12px; height: 12px; border: 1px solid {c['dim']}; background: {c['bg']}; }}
QRadioButton::indicator {{ border-radius: 7px; }}
QCheckBox::indicator:checked, QRadioButton::indicator:checked, QTreeView::indicator:checked, QTableView::indicator:checked {{ background: {c['text']}; border-color: {c['text']}; }}
QTreeView::indicator:indeterminate {{ background: {c['border']}; border-color: {c['dim']}; }}
QCheckBox::indicator:hover, QRadioButton::indicator:hover, QTreeView::indicator:hover {{ border-color: {c['text']}; }}
QCheckBox::indicator:disabled, QRadioButton::indicator:disabled {{ border-color: {c['grid']}; }}

QTableView, QTreeView, QListView {{ background: {c['bg']}; alternate-background-color: {c['field']}; gridline-color: {c['grid']}; border: 1px solid {c['border']}; }}
QTableView::item, QTreeView::item {{ padding: 0 6px; border: none; }}
QTableView::item:selected, QTreeView::item:selected, QListView::item:selected {{ background: {c['selection']}; color: {c['text']}; }}
QTableView::item:hover, QTreeView::item:hover {{ background: {c['hover']}; }}
QTreeView::branch {{ background: transparent; }}
QTreeView::branch:has-children:closed {{ image: url({branch_closed}); }}
QTreeView::branch:has-children:open {{ image: url({branch_open}); }}
QHeaderView {{ background: {c['panel']}; border: none; }}
QHeaderView::section {{ background: {c['panel']}; color: {c['dim']}; border: none; border-bottom: 1px solid {c['border']}; border-right: 1px solid {c['grid']}; padding: 4px 6px; font-weight: 500; font-size: 11px; }}
QTableCornerButton::section {{ background: {c['panel']}; border: none; }}

QScrollBar:vertical {{ background: {c['bg']}; width: 10px; margin: 0; border-left: 1px solid {c['grid']}; }}
QScrollBar:horizontal {{ background: {c['bg']}; height: 10px; margin: 0; border-top: 1px solid {c['grid']}; }}
QScrollBar::handle {{ background: {c['border']}; min-height: 24px; min-width: 24px; }}
QScrollBar::handle:hover {{ background: {c['dim']}; }}
QScrollBar::add-line, QScrollBar::sub-line {{ width: 0; height: 0; }}
QScrollBar::add-page, QScrollBar::sub-page {{ background: transparent; }}

QSlider::groove:horizontal {{ height: 2px; background: {c['border']}; }}
QSlider::sub-page:horizontal {{ background: {c['text']}; }}
QSlider::handle:horizontal {{ width: 8px; height: 16px; margin: -7px 0; background: {c['text']}; }}
QSlider::handle:horizontal:disabled {{ background: {c['disabled']}; }}
QProgressBar {{ border: 1px solid {c['border']}; background: {c['bg']}; text-align: center; height: 10px; }}
QProgressBar::chunk {{ background: {c['text']}; }}

QSplitter::handle {{ background: {c['border']}; }}
QSplitter::handle:horizontal {{ width: 1px; }}
QSplitter::handle:vertical {{ height: 1px; }}
QDockWidget {{ color: {c['dim']}; titlebar-close-icon: none; }}
QDockWidget::title {{ background: {c['panel']}; padding: 5px 8px; border-top: 1px solid {c['border']}; border-bottom: 1px solid {c['border']}; }}
QStatusBar {{ background: {c['panel']}; border-top: 1px solid {c['border']}; color: {c['dim']}; }}
QStatusBar::item {{ border: none; }}
QStatusBar QLabel {{ color: {c['dim']}; padding: 2px 8px; }}
QMenuBar {{ background: {c['panel']}; border-bottom: 1px solid {c['border']}; }}
QMenuBar::item {{ padding: 4px 10px; background: transparent; }}
QMenuBar::item:selected, QMenu::item:selected {{ background: {c['text']}; color: {c['bg']}; }}
QMenu {{ background: {c['panel']}; border: 1px solid {c['text']}; padding: 4px 0; }}
QMenu::item {{ padding: 4px 20px; }}
QMenu::separator {{ height: 1px; background: {c['border']}; margin: 4px 0; }}
QToolTip {{ background: {c['bg']}; color: {c['text']}; border: 1px solid {c['text']}; padding: 4px 6px; }}
QDialog {{ background: {c['bg']}; }}
QFrame[role="strip"] {{ background: {c['panel']}; border-top: 1px solid {c['border']}; }}
QFrame[role="strip"] QLabel {{ background: transparent; }}
QFrame[role="strip"] QLabel[state="warn"] {{ background: {c['warn']}; color: {c['bg']}; }}
QFrame[role="strip"] QLabel[state="error"] {{ background: {c['text']}; color: {c['bg']}; }}

*[state="warn"] {{ background: {c['warn']}; color: {c['bg']}; border-color: {c['warn']}; }}
*[state="error"] {{ background: {c['text']}; color: {c['bg']}; border-color: {c['text']}; }}
"""
