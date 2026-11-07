"""Frame specs: `FRAME:signal=value,signal=value` (physical values, encoded from the DBC)
or `FRAME:raw=0102...` (payload bytes, for signal-less frames such as MPPT_NODE)."""

from __future__ import annotations

from dataclasses import dataclass

from itest.dbc import Dbc, DbcError


class SpecError(Exception):
    pass


@dataclass(frozen=True)
class FrameSpec:
    name: str
    values: dict[str, float]
    raw: bytes | None


def parse_spec(text: str) -> FrameSpec:
    name, sep, rest = text.partition(":")
    name = name.strip()
    if not name or not sep or not rest.strip():
        raise SpecError(f"bad frame spec {text!r}: expected FRAME:signal=value[,signal=value] or FRAME:raw=HEX")
    pairs = [p.strip() for p in rest.split(",") if p.strip()]
    if len(pairs) == 1 and pairs[0].startswith("raw="):
        try:
            return FrameSpec(name, {}, bytes.fromhex(pairs[0][4:]))
        except ValueError:
            raise SpecError(f"bad hex in {text!r}") from None
    values: dict[str, float] = {}
    for p in pairs:
        key, eq, val = p.partition("=")
        if not eq:
            raise SpecError(f"bad signal assignment {p!r} in {text!r}")
        try:
            values[key.strip()] = float(val)
        except ValueError:
            raise SpecError(f"bad number {val!r} in {text!r}") from None
    return FrameSpec(name, values, None)


def encode_spec(dbc: Dbc, spec: FrameSpec) -> tuple[int, bool, bytes]:
    try:
        if spec.raw is not None:
            return dbc.raw_frame(spec.name, spec.raw)
        return dbc.encode(spec.name, spec.values)
    except DbcError as e:
        raise SpecError(str(e)) from None
