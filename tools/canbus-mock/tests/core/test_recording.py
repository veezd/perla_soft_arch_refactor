import csv
from datetime import datetime, timedelta, timezone

import polars as pl
import pytest

from canbus_mock.core.recording import RecordingError, load_recording

HEADER = ["timestamp", "frame_name", "sig_name", "sig_val", "unit"]
BASE = datetime(2026, 8, 19, 18, 58, 43, tzinfo=timezone(timedelta(hours=2)))
MOTOR_ALL = {"Speed": 0, "Torque": 0, "Gear": 0, "Enabled": 0, "Temp": 0}


def ts(offset_ns: int = 0, tz_hours: int = 2) -> str:
    """Timestamp in the recorder's format: 7 fractional digits + offset."""
    dt = BASE + timedelta(microseconds=offset_ns // 1000)
    dt = dt.astimezone(timezone(timedelta(hours=tz_hours)))
    frac = (offset_ns % 1_000_000_000) // 100 + 668344  # .0668344 at offset 0
    sign = "+" if tz_hours >= 0 else "-"
    return f"{dt:%Y-%m-%dT%H:%M:%S}.{frac:07d}{sign}{abs(tz_hours):02d}:00"


def write_csv(tmp_path, rows):
    path = tmp_path / "rec.csv"
    with path.open("w", newline="") as f:
        w = csv.writer(f)
        w.writerow(HEADER)
        for r in rows:
            w.writerow(list(r) + [""] * (5 - len(r)))
    return path


S = 1_000_000_000


def test_groups_rows_into_instances_and_sorts(tmp_path, test_dbc):
    path = write_csv(tmp_path, [(ts(2 * S), "NoCycle", "Raw", 7), (ts(1 * S), "NoCycle", "Raw", 5)])
    rec, rep = load_recording(path, test_dbc)
    assert [i.frame.values["Raw"] for i in rec.instances] == [5, 7]
    assert rec.instances[1].t_ns - rec.instances[0].t_ns == S
    assert rep.entries == [] and rep.skipped_instances == 0


def test_rows_of_one_instance_form_one_frame(tmp_path, test_dbc):
    rows = [(ts(), "Motor", name, v) for name, v in MOTOR_ALL.items()]
    rec, _ = load_recording(write_csv(tmp_path, rows), test_dbc)
    assert len(rec.instances) == 1 and rec.frame_counts == {"Motor": 1}


def test_keeps_100ns_resolution(tmp_path, test_dbc):
    path = write_csv(tmp_path, [(ts(100), "NoCycle", "Raw", 2), (ts(0), "NoCycle", "Raw", 1)])
    rec, _ = load_recording(path, test_dbc)
    assert [i.frame.values["Raw"] for i in rec.instances] == [1, 2]
    assert rec.instances[1].t_ns - rec.instances[0].t_ns == 100


def test_missing_signal_carries_forward(tmp_path, test_dbc):
    rows = [(ts(), "Motor", n, 10 if n == "Speed" else 0) for n in MOTOR_ALL]
    rows.append((ts(S), "Motor", "Torque", 1))
    rec, _ = load_recording(write_csv(tmp_path, rows), test_dbc)
    assert rec.instances[1].frame.values["Speed"] == 10
    assert rec.instances[1].frame.values["Torque"] == 1


def test_first_partial_instance_uses_defaults(tmp_path, test_dbc, motor):
    rec, _ = load_recording(write_csv(tmp_path, [(ts(), "Motor", "Speed", 5)]), test_dbc)
    values = rec.instances[0].frame.values
    assert values["Speed"] == 5
    assert values["Torque"] == motor.signal("Torque").default()


def test_bad_rows_skip_whole_instance_and_are_reported(tmp_path, test_dbc):
    rows = [
        (ts(0), "Motor", "Speed", 600),  # out of range
        (ts(0), "Motor", "Gear", 1),  # same instance, valid row -> instance still skipped
        (ts(1 * S), "Ghost", "X", 1),  # unknown frame
        (ts(2 * S), "NoCycle", "Raw", "x"),  # bad value
        ("garbage", "NoCycle", "Raw", 1),  # bad timestamp
        (ts(3 * S), "Motor", "Nope", 1),  # unknown signal
        (ts(4 * S), "NoCycle", "Raw", 3),  # valid
    ]
    rec, rep = load_recording(write_csv(tmp_path, rows), test_dbc)
    assert [i.frame.values["Raw"] for i in rec.instances] == [3]
    assert rep.counts() == {
        "out of range": 1,
        "unknown frame": 1,
        "bad value": 1,
        "bad timestamp": 1,
        "unknown signal": 1,
    }
    assert rep.skipped_instances == 4
    out_of_range = next(e for e in rep.entries if e.reason == "out of range")
    assert (out_of_range.row, out_of_range.frame, out_of_range.signal) == (1, "Motor", "Speed")
    assert next(e for e in rep.entries if e.reason == "bad timestamp").row == 5


def test_skipped_instance_does_not_feed_carry_forward(tmp_path, test_dbc):
    rows = [
        (ts(0), "NoCycle", "Raw", 1),
        (ts(S), "NoCycle", "Raw", 70000),  # out of range for 16 bit
        (ts(2 * S), "Motor", "Speed", 2),
    ]
    rec, _ = load_recording(write_csv(tmp_path, rows), test_dbc)
    assert [i.frame.name for i in rec.instances] == ["NoCycle", "Motor"]


def test_unit_mismatch_is_info_and_value_kept(tmp_path, test_dbc):
    rows = [(ts(), "Motor", "Speed", 5, "mph"), (ts(S), "Motor", "Speed", 6, "km/h"), (ts(2 * S), "Motor", "Gear", 1, "")]
    rec, rep = load_recording(write_csv(tmp_path, rows), test_dbc)
    assert len(rec.instances) == 3
    assert [(e.level, e.reason, e.row) for e in rep.entries] == [("info", "unit mismatch", 1)]


def test_mixed_utc_offsets_order_by_instant(tmp_path, test_dbc):
    rows = [
        ("2026-10-25T09:30:00.0000000+01:00", "NoCycle", "Raw", 2),  # 08:30Z
        ("2026-10-25T10:00:00.0000000+02:00", "NoCycle", "Raw", 1),  # 08:00Z
    ]
    rec, _ = load_recording(write_csv(tmp_path, rows), test_dbc)
    assert [i.frame.values["Raw"] for i in rec.instances] == [1, 2]
    assert rec.utc_offset == timedelta(hours=2)


def test_parquet_with_string_and_datetime_timestamps(tmp_path, test_dbc):
    strings = pl.DataFrame(
        {"timestamp": [ts(S), ts(0)], "frame_name": ["NoCycle"] * 2, "sig_name": ["Raw"] * 2,
         "sig_val": [2.0, 1.0], "unit": [None, None]}
    )
    strings.write_parquet(tmp_path / "s.parquet")
    rec, _ = load_recording(tmp_path / "s.parquet", test_dbc)
    assert [i.frame.values["Raw"] for i in rec.instances] == [1, 2]

    dts = strings.with_columns(
        pl.col("timestamp").str.to_datetime(format="%Y-%m-%dT%H:%M:%S%.f%:z", time_unit="ns")
    )
    dts.write_parquet(tmp_path / "d.parquet")
    rec2, _ = load_recording(tmp_path / "d.parquet", test_dbc)
    assert [i.t_ns for i in rec2.instances] == [i.t_ns for i in rec.instances]


def test_no_valid_instances_raises(tmp_path, test_dbc):
    with pytest.raises(RecordingError):
        load_recording(write_csv(tmp_path, [(ts(), "Ghost", "X", 1)]), test_dbc)


def test_missing_column_raises(tmp_path, test_dbc):
    path = tmp_path / "bad.csv"
    path.write_text("timestamp,frame_name,sig_name,unit\n")
    with pytest.raises(RecordingError, match="sig_val"):
        load_recording(path, test_dbc)


def test_unsupported_suffix_raises(tmp_path, test_dbc):
    path = tmp_path / "rec.txt"
    path.write_text("x")
    with pytest.raises(RecordingError):
        load_recording(path, test_dbc)
