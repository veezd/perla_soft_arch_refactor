"""Every string the UI shows for IDs, values, rates, ages, timestamps and raw bytes."""

from __future__ import annotations

import math
import time

from canbus_viewer.core.frames import Signal

MAX_STANDARD_ID = 0x7FF
SIG_DIGITS = 6


def format_id(frame_id: int) -> str:
    return f"{frame_id:08X}" if frame_id > MAX_STANDARD_ID else f"{frame_id:03X}"


def format_number(v: float) -> str:
    if not math.isfinite(v):
        return str(v)
    if v == 0:
        return "0"
    a = abs(v)
    if a >= 1e9 or a < 1e-4:
        return f"{v:.{SIG_DIGITS}g}"
    if v.is_integer():
        return str(int(v))
    decimals = max(0, SIG_DIGITS - math.floor(math.log10(a)) - 1)
    text = f"{v:.{decimals}f}"
    if "." in text:
        text = text.rstrip("0").rstrip(".")
    return "0" if text == "-0" else text


def format_value(signal: Signal) -> str:
    return signal.label or format_number(signal.value)


def format_value_detailed(signal: Signal) -> str:
    number = format_number(signal.value)
    return f"{signal.label} ({number})" if signal.label else number


def format_rate(hz: float | None) -> str:
    return "—" if hz is None else f"{hz:,.1f}"


def format_age(ns: int | None) -> str:
    if ns is None:
        return "—"
    s = ns / 1e9
    if s < 1:
        return f"{s:.2f} s"
    if s < 60:
        return f"{s:.1f} s"
    whole = int(s)
    if whole < 3600:
        return f"{whole // 60}m{whole % 60:02d}s"
    return f"{whole // 3600}h{whole % 3600 // 60:02d}m"


def format_time(ns: int) -> str:
    seconds, rest = divmod(ns, 10**9)
    return time.strftime("%H:%M:%S", time.localtime(seconds)) + f".{rest // 10**6:03d}"


def format_delta_ms(ns: int | None) -> str:
    return "" if ns is None else f"{ns / 1e6:.3f}"


def format_raw(data: bytes) -> str:
    return " ".join(f"{b:02X}" for b in data) or "—"
