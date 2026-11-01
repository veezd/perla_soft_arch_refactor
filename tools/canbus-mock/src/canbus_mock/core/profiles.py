"""GENERATOR profiles as JSON; every entry is validated on its own so stale profiles still load."""

from __future__ import annotations

import json
from collections.abc import Mapping
from pathlib import Path
from typing import Any

from canbus_mock.core.dbc import Dbc, ValidationError
from canbus_mock.core.generator import FramePlan, GeneratorConfig, default_plan
from canbus_mock.core.values import Constant, make_constant, make_random

PROFILE_VERSION = 1
MODES = ("periodic", "sequential", "random")
PHASES = ("spread", "aligned")


def dumps_profile(config: GeneratorConfig, plans: Mapping[str, FramePlan]) -> str:
    frames = {}
    for name, plan in plans.items():
        signals = {}
        for sig, src in plan.sources.items():
            if isinstance(src, Constant):
                signals[sig] = {"kind": "constant", "value": src.value}
            else:
                signals[sig] = {"kind": "random", "min": src.lo, "max": src.hi}
        frames[name] = {"period_ms": round(plan.period_s * 1000, 6), "signals": signals}
    return json.dumps(
        {
            "version": PROFILE_VERSION,
            "mode": config.mode,
            "order": list(config.order),
            "gap_ms": round(config.gap_s * 1000, 6),
            "repeat": config.repeat,
            "count": config.count,
            "phase": config.phase,
            "frames": frames,
        },
        indent=2,
    )


def loads_profile(text: str, dbc: Dbc) -> tuple[GeneratorConfig, dict[str, FramePlan], list[str]]:
    try:
        data = json.loads(text)
    except json.JSONDecodeError as e:
        raise ValueError(f"not a profile: {e}") from None
    if not isinstance(data, dict) or data.get("version") != PROFILE_VERSION:
        raise ValueError(f"unsupported profile version (expected {PROFILE_VERSION})")

    errors: list[str] = []
    plans: dict[str, FramePlan] = {}
    for name, entry in (data.get("frames") or {}).items():
        try:
            spec = dbc.frame(name)
        except KeyError:
            errors.append(f"frame {name}: not in DBC")
            continue
        plans[name] = _load_plan(spec, entry if isinstance(entry, dict) else {}, errors)

    order = []
    for name in data.get("order") or []:
        if name in plans:
            order.append(name)
        elif name not in (data.get("frames") or {}):
            try:
                plans[name] = default_plan(dbc.frame(name))
                order.append(name)
            except KeyError:
                errors.append(f"frame {name}: not in DBC")

    mode = data.get("mode", "periodic")
    if mode not in MODES:
        errors.append(f"mode {mode!r}: unknown, using periodic")
        mode = "periodic"
    phase = data.get("phase", "spread")
    if phase not in PHASES:
        errors.append(f"phase {phase!r}: unknown, using spread")
        phase = "spread"
    defaults = GeneratorConfig()
    config = GeneratorConfig(
        mode=mode,
        order=tuple(order),
        gap_s=_positive(data.get("gap_ms"), defaults.gap_s * 1000, "gap_ms", errors) / 1000,
        repeat=bool(data.get("repeat", defaults.repeat)),
        count=int(_positive(data.get("count"), defaults.count, "count", errors)),
        phase=phase,
    )
    return config, plans, errors


def save_profile(path: Path, config: GeneratorConfig, plans: Mapping[str, FramePlan]) -> None:
    Path(path).write_text(dumps_profile(config, plans))


def load_profile(path: Path, dbc: Dbc) -> tuple[GeneratorConfig, dict[str, FramePlan], list[str]]:
    try:
        text = Path(path).read_text()
    except OSError as e:
        raise ValueError(f"cannot read {path}: {e}") from None
    return loads_profile(text, dbc)


def _load_plan(spec, entry: dict[str, Any], errors: list[str]) -> FramePlan:
    plan = default_plan(spec)
    if "period_ms" in entry:
        try:
            plan = plan.with_period(float(entry["period_ms"]) / 1000)
        except (ValidationError, TypeError, ValueError) as e:
            errors.append(f"{spec.name} period: {e}")
    for sig_name, src in (entry.get("signals") or {}).items():
        try:
            sig = spec.signal(sig_name)
        except KeyError:
            errors.append(f"{spec.name}.{sig_name}: signal not in DBC")
            continue
        try:
            if src.get("kind") == "random":
                plan = plan.with_source(sig_name, make_random(sig, src["min"], src["max"]))
            else:
                plan = plan.with_source(sig_name, make_constant(sig, src["value"]))
        except (ValidationError, KeyError, AttributeError, TypeError) as e:
            errors.append(f"{spec.name}.{sig_name}: {e}")
    return plan


def _positive(value: Any, default: float, label: str, errors: list[str]) -> float:
    if value is None:
        return default
    try:
        v = float(value)
    except (TypeError, ValueError):
        v = -1
    if v > 0:
        return v
    errors.append(f"{label} {value!r}: must be positive, using {default:g}")
    return default
