"""Tiny predicate language over protobuf messages, e.g.

    speed.speed_kmh ~= 21.99:0.05 and speed.freshness == FRESH
    services[can-bridge].state == OFFLINE
    faults.top.# == 0
    soc_pct unset

Path:  field(.field)*, `name[key]` picks the repeated-message element whose `service` (or `node`)
       equals key, `name[*]` means "any element", `name[3]` an index, `#` the length of a repeated field.
Ops:   == != > >= < <= (numbers), ~= value:tolerance, contains (strings), set / unset (field presence).
Enums: written with or without their type prefix (`FRESH` or `FRESHNESS_FRESH`).
With several candidates (`[*]`) a predicate holds when any candidate satisfies it (`!=`: when none equals).
"""

from __future__ import annotations

import re
from dataclasses import dataclass
from typing import Any

_SEG = re.compile(r"^(\w+|#)(?:\[([^\]]*)\])?$")
_OPS = ("==", "!=", ">=", "<=", "~=", ">", "<", "contains")
_KEY_FIELDS = ("service", "node")
_MISSING = object()


class PredicateError(Exception):
    pass


@dataclass(frozen=True)
class Predicate:
    path: list[tuple[str, str | None]]
    op: str
    arg: str
    text: str

    def holds(self, msg: Any) -> bool:
        cands = _resolve(msg, self.path)
        if self.op == "set":
            return any(c[0] is not _MISSING for c in cands)
        if self.op == "unset":
            return all(c[0] is _MISSING for c in cands)
        present = [c for c in cands if c[0] is not _MISSING]
        if self.op == "!=":
            return not any(_compare("==", v, fd, self.arg) for v, fd in present)
        return any(_compare(self.op, v, fd, self.arg) for v, fd in present)

    def describe(self, msg: Any) -> str:
        shown = []
        for v, fd in _resolve(msg, self.path):
            shown.append("<unset>" if v is _MISSING else _show(v, fd))
        return f"{self.text}   [actual: {', '.join(shown) if shown else '<no such element>'}]"


def parse_predicate(text: str) -> Predicate:
    s = text.strip()
    for unary in ("unset", "set"):
        if s.endswith(" " + unary):
            return Predicate(_parse_path(s[: -len(unary)].strip()), unary, "", text.strip())
    m = re.match(r"^(\S+)\s*(==|!=|>=|<=|~=|>|<)\s*(.+)$", s) or re.match(r"^(\S+)\s+(contains)\s+(.+)$", s)
    if not m:
        raise PredicateError(f"cannot parse predicate {text!r}")
    path, op, arg = m.group(1), m.group(2), m.group(3).strip()
    if op == "~=" and ":" not in arg:
        raise PredicateError(f"{text!r}: '~=' needs value:tolerance")
    return Predicate(_parse_path(path), op, arg, s)


def parse_conjunction(text: str) -> list[Predicate]:
    return [parse_predicate(p) for p in re.split(r"\s+and\s+", text.strip()) if p.strip()]


def _parse_path(path: str) -> list[tuple[str, str | None]]:
    out = []
    for seg in _split_path(path):
        m = _SEG.match(seg)
        if not m:
            raise PredicateError(f"bad path segment {seg!r} in {path!r}")
        out.append((m.group(1), m.group(2)))
    if not out:
        raise PredicateError("empty path")
    return out


def _split_path(path: str) -> list[str]:
    parts, depth, cur = [], 0, ""
    for ch in path:
        if ch == "[":
            depth += 1
        elif ch == "]":
            depth -= 1
        if ch == "." and depth == 0:
            parts.append(cur)
            cur = ""
        else:
            cur += ch
    parts.append(cur)
    return parts


def _resolve(msg: Any, path: list[tuple[str, str | None]]) -> list[tuple[Any, Any]]:
    """Candidates as (value, field descriptor or None). Value is _MISSING for an unset field."""
    cur: list[tuple[Any, Any]] = [(msg, None)]
    for name, index in path:
        nxt: list[tuple[Any, Any]] = []
        for obj, _ in cur:
            if obj is _MISSING:
                nxt.append((_MISSING, None))
                continue
            if name == "#":
                nxt.append((len(obj), None))
                continue
            fd = obj.DESCRIPTOR.fields_by_name.get(name)
            if fd is None:
                raise PredicateError(f"{obj.DESCRIPTOR.full_name} has no field {name!r}")
            value = getattr(obj, name)
            if fd.is_repeated:  # also map fields: not supported, the test does not need them
                if index is None:
                    nxt.append((value, fd))
                else:
                    nxt.extend((e, fd) for e in _select(value, index))
                continue
            if index is not None:
                raise PredicateError(f"{name} is not repeated, cannot index it")
            if not _is_set(obj, fd):
                nxt.append((_MISSING, fd))
            else:
                nxt.append((value, fd))
        cur = nxt
    return cur


def _is_set(obj: Any, fd: Any) -> bool:
    try:
        return obj.HasField(fd.name)
    except ValueError:  # field without presence (plain proto3 scalar): always "set"
        return True


def _select(container: Any, index: str) -> list[Any]:
    if index == "*":
        return list(container)
    if index.lstrip("-").isdigit():
        i = int(index)
        return [container[i]] if -len(container) <= i < len(container) else []
    for e in container:
        for key_field in _KEY_FIELDS:
            if key_field in e.DESCRIPTOR.fields_by_name and getattr(e, key_field) == index:
                return [e]
    return []


def _enum_prefix(enum_name: str) -> str:
    return re.sub(r"(?<!^)(?=[A-Z])", "_", enum_name).upper() + "_"


def _enum_names(fd: Any, number: int) -> set[str]:
    full = fd.enum_type.values_by_number[number].name if number in fd.enum_type.values_by_number else str(number)
    prefix = _enum_prefix(fd.enum_type.name)
    return {full, full[len(prefix):]} if full.startswith(prefix) else {full}


def _show(value: Any, fd: Any) -> str:
    if fd is not None and fd.enum_type is not None and isinstance(value, int) and not isinstance(value, bool):
        return sorted(_enum_names(fd, value), key=len)[0]
    if hasattr(value, "DESCRIPTOR"):
        return f"<{value.DESCRIPTOR.name}>"
    if isinstance(value, float):
        return f"{value:.6g}"
    return str(value)


def _compare(op: str, value: Any, fd: Any, arg: str) -> bool:
    if hasattr(value, "DESCRIPTOR") or (fd is not None and fd.is_repeated and not isinstance(value, (int, float, str, bool))):
        raise PredicateError(f"cannot compare a message or a repeated field with {arg!r}; select a scalar")
    arg = arg.strip().strip("'\"") if op == "contains" or not _looks_numeric(arg.split(":")[0]) else arg
    if fd is not None and fd.enum_type is not None:
        if op not in ("==", "!="):
            raise PredicateError("enum fields only support == and !=")
        return arg in _enum_names(fd, int(value))
    if isinstance(value, bool):
        if op != "==":
            raise PredicateError("bool fields only support == and !=")
        return value == (arg.lower() == "true")
    if isinstance(value, str):
        if op == "contains":
            return arg in value
        if op == "==":
            return value == arg
        raise PredicateError(f"operator {op} is not supported for strings")
    # numbers (int, float; the `#` length is an int without a descriptor)
    if op == "~=":
        want, tol = (float(x) for x in arg.split(":", 1))
        return abs(float(value) - want) <= tol
    want_f = float(arg)
    got = float(value)
    return {"==": got == want_f, ">=": got >= want_f, "<=": got <= want_f, ">": got > want_f, "<": got < want_f}[op]


def _looks_numeric(s: str) -> bool:
    try:
        float(s)
        return True
    except ValueError:
        return False
