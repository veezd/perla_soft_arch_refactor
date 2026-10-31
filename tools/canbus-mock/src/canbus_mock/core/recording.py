"""Load CSV/Parquet recordings into encoded, time-ordered frame instances."""

from __future__ import annotations

import re
from collections import Counter
from collections.abc import Mapping
from dataclasses import dataclass, field
from datetime import timedelta
from pathlib import Path
from types import MappingProxyType
from typing import Literal

import polars as pl

from canbus_mock.core.dbc import Dbc, ValidationError
from canbus_mock.core.frames import OutFrame, build_frame

COLUMNS = ("timestamp", "frame_name", "sig_name", "sig_val", "unit")
TIMESTAMP_FORMAT = "%Y-%m-%dT%H:%M:%S%.f%:z"
_OFFSET_RE = re.compile(r"(?:([+-])(\d\d):(\d\d)|Z)$")


class RecordingError(Exception):
    """The recording cannot be used at all."""


@dataclass(frozen=True, slots=True)
class Instance:
    t_ns: int  # UTC epoch nanoseconds
    frame: OutFrame


@dataclass(frozen=True)
class Recording:
    path: Path
    instances: tuple[Instance, ...]
    utc_offset: timedelta
    frame_counts: Mapping[str, int]

    @property
    def start_ns(self) -> int:
        return self.instances[0].t_ns

    @property
    def end_ns(self) -> int:
        return self.instances[-1].t_ns


@dataclass(frozen=True, slots=True)
class ReportEntry:
    level: Literal["error", "info"]
    row: int | None
    frame: str
    signal: str
    reason: str


@dataclass
class LoadReport:
    entries: list[ReportEntry] = field(default_factory=list)
    skipped_instances: int = 0

    def counts(self) -> dict[str, int]:
        return dict(Counter(e.reason for e in self.entries))


def load_recording(path: Path, dbc: Dbc) -> tuple[Recording, LoadReport]:
    df = _read(Path(path))
    report = LoadReport()
    rows = _normalise(df).to_dicts()

    groups: dict[tuple[int, str], list[dict]] = {}
    for r in rows:
        if r["t_ns"] is None:
            report.entries.append(ReportEntry("error", r["row"], r["frame_name"] or "", r["sig_name"] or "", "bad timestamp"))
            continue
        groups.setdefault((r["t_ns"], r["frame_name"]), []).append(r)

    instances: list[Instance] = []
    last_values: dict[str, dict[str, float]] = {}
    first_raw_ts: str | None = None
    for (t_ns, name), group in sorted(groups.items(), key=lambda kv: (kv[0][0], kv[1][0]["row"])):
        values = _instance_values(dbc, name, group, report)
        if values is None:
            report.skipped_instances += 1
            continue
        spec = dbc.frame(name)
        merged = (last_values.get(name) or spec.default_values()) | values
        try:
            frame = build_frame(spec, merged)
        except ValidationError as e:
            report.entries.append(ReportEntry("error", group[0]["row"], name, "", f"out of range: {e}"))
            report.skipped_instances += 1
            continue
        last_values[name] = merged
        instances.append(Instance(t_ns, frame))
        if first_raw_ts is None:
            first_raw_ts = group[0]["ts_raw"]

    if not instances:
        raise RecordingError(f"{path}: no valid frame instances")
    report.entries.sort(key=lambda e: (e.row is None, e.row or 0))
    return (
        Recording(
            path=Path(path),
            instances=tuple(instances),
            utc_offset=_offset(first_raw_ts),
            frame_counts=MappingProxyType(dict(Counter(i.frame.name for i in instances))),
        ),
        report,
    )


def _read(path: Path) -> pl.DataFrame:
    suffix = path.suffix.lower()
    try:
        if suffix == ".csv":
            df = pl.read_csv(path, infer_schema=False)
        elif suffix in (".parquet", ".pq"):
            df = pl.read_parquet(path)
        else:
            raise RecordingError(f"{path.name}: unsupported file type (use .csv or .parquet)")
    except (OSError, pl.exceptions.PolarsError) as e:
        raise RecordingError(f"cannot read {path}: {e}") from None
    missing = [c for c in COLUMNS if c not in df.columns]
    if missing:
        raise RecordingError(f"{path.name}: missing column(s) {', '.join(missing)}")
    return df


def _normalise(df: pl.DataFrame) -> pl.DataFrame:
    """Columns: row (1-based), t_ns (UTC ns or null), ts_raw, frame_name, sig_name, value, unit."""
    ts = df.schema["timestamp"]
    if ts == pl.String:
        parsed = pl.col("timestamp").str.to_datetime(format=TIMESTAMP_FORMAT, time_unit="ns", strict=False)
        raw = pl.col("timestamp")
    elif isinstance(ts, pl.Datetime):
        parsed = pl.col("timestamp").dt.cast_time_unit("ns")
        if ts.time_zone is None:
            parsed = parsed.dt.replace_time_zone("UTC")
        raw = pl.lit(None, dtype=pl.String)
    else:
        raise RecordingError(f"timestamp column has unsupported type {ts}")
    return df.with_row_index("row", offset=1).select(
        pl.col("row"),
        parsed.dt.epoch("ns").alias("t_ns"),
        raw.alias("ts_raw"),
        pl.col("frame_name").cast(pl.String),
        pl.col("sig_name").cast(pl.String),
        pl.col("sig_val").cast(pl.String).str.strip_chars().cast(pl.Float64, strict=False).alias("value"),
        pl.col("unit").cast(pl.String).fill_null("").str.strip_chars(),
    )


def _instance_values(dbc: Dbc, name: str, group: list[dict], report: LoadReport) -> dict[str, float] | None:
    """Validated {signal: value} for one instance, or None if any row is bad (all reported)."""
    try:
        spec = dbc.frame(name)
    except KeyError:
        report.entries.append(ReportEntry("error", group[0]["row"], name, group[0]["sig_name"] or "", "unknown frame"))
        return None
    values: dict[str, float] = {}
    ok = True
    for r in group:
        sig_name = r["sig_name"] or ""

        def bad(reason: str) -> None:
            report.entries.append(ReportEntry("error", r["row"], name, sig_name, reason))

        try:
            sig = spec.signal(sig_name)
        except KeyError:
            bad("unknown signal")
            ok = False
            continue
        if r["value"] is None:
            bad("bad value")
            ok = False
            continue
        try:
            values[sig_name] = sig.validate(r["value"])
        except ValidationError:
            bad("out of range" if r["value"] == r["value"] else "bad value")  # NaN != NaN
            ok = False
            continue
        if r["unit"] and r["unit"] != sig.unit:
            report.entries.append(ReportEntry("info", r["row"], name, sig_name, "unit mismatch"))
    return values if ok else None


def _offset(raw: str | None) -> timedelta:
    m = _OFFSET_RE.search(raw or "")
    if not m or not m.group(1):
        return timedelta(0)
    sign = -1 if m.group(1) == "-" else 1
    return sign * timedelta(hours=int(m.group(2)), minutes=int(m.group(3)))
