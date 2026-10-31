# canbus-mock Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A PySide6 desktop tool that transmits raw CAN frames on SocketCAN. It has two modes: REPLAY (CSV/Parquet recordings with the exact recorded timing) and GENERATOR (frames synthesised from the DBC).

**Architecture:** A pure-Python `core` package holds all domain logic: DBC wrapper and validation, recording loader, schedules, value sources, send engine, profiles. It is unit-tested and has no Qt. A thin `gui` package (PySide6) wires views to core. The single send thread consumes a `Schedule` (`peek`/`advance`) and writes to a `Sink`. The GUI drains TX records from a deque on a QTimer and publishes live edits by swapping immutable objects.

**Tech Stack:** Python ≥ 3.12 (dev machine: 3.14), uv, PySide6 ≥ 6.8, python-can ≥ 4.4 (socketcan), cantools ≥ 40, polars ≥ 1.20, pytest.

**Spec:** [`docs/SPEC.md`](../SPEC.md) (behaviour). Structure: [`docs/ARCHITECTURE.md`](../ARCHITECTURE.md). Read both before any task.

## Global Constraints

- All paths below are relative to `tools/canbus-mock/`. Run every command from there.
- `src/canbus_mock/core/` never imports `PySide6` or `canbus_mock.gui`.
- Range and validation rules exist only in `core/dbc.py` (`SignalSpec.validate`). Every other module calls it.
- Config objects crossing threads (`FramePlan`, value sources, `GeneratorConfig`) are frozen dataclasses. Live edits replace them; they are never mutated.
- One engine thread sends. The GUI never calls `Sink.send`. There is no Qt signal per frame: the GUI drains the deque on a QTimer at ~30 Hz.
- UI colours come only from `gui/theme.py`: background `#0a0a0a` plus shades of the phosphor colour. Default phosphor `#d6d3c4`; presets P1 green `#33ff66`, P3 amber `#ffb000`. Font: IBM Plex Mono, bundled.
- Warning = `[!]` + dim reverse video. Error = `[X]` + full reverse video + short blink. Status-bar prefixes `WARN` / `ERR`.
- Thresholds: late send > 1 ms; bus load warn ≥ 70 %, error > 100 %; default bitrate 500 kbit/s; default period for frames with no DBC cycle 1000 ms; replay speeds 0.25, 0.5, 1, 2, 5, 10; default loop gap 0 ms.
- Tests cover `core` only (user decision). GUI tasks are verified by the offscreen snapshot (Task 9) plus a manual run.
- Commit at the end of each task only if the user has authorised commits for this execution run. Otherwise leave the changes staged-ready and report.

## Review Focus

1. **Cycle with zero-length span:** a filter leaving one instance (or identical timestamps), Cycle on, loop gap 0 → must not flood the bus. Each loop lasts at least 1 ms (`MIN_LOOP_PERIOD_S`). Test in Task 4.
2. **Mixed UTC offsets in one recording (DST switch):** instances are ordered by the true UTC instant, and display uses the first valid row's offset. Test in Task 3.
3. **Interface disappears mid-run:** every send raises; errors are counted, the engine keeps going, and Stop still returns promptly. Test in Task 6.
4. **Profile saved against an older DBC:** a removed frame or signal, or a value now out of range, is rejected per entry with a message, and the rest loads. Test in Task 7.
5. **DLC-0 frames and an empty enum range:** `Pedals_END` encodes to `b""`. Random on an enum whose `[min,max]` holds no named value is rejected. Tests in Tasks 2 and 5.

## File Structure

```
tools/canbus-mock/
  pyproject.toml  .gitignore
  src/canbus_mock/
    __init__.py  app.py
    core/__init__.py  dbc.py  frames.py  recording.py  replay.py  values.py
         generator.py  engine.py  bus.py  busload.py  profiles.py
    gui/__init__.py  theme.py  crt.py  snapshot.py  settings_dialog.py  main_window.py
        replay_view.py  generator_view.py  bus_log.py
        widgets/__init__.py  frame_checklist.py  range_slider.py  signal_editor.py
        resources/fonts/IBMPlexMono-{Regular,Medium,Bold}.ttf  OFL.txt
  tests/conftest.py  tests/fixtures/test.dbc  tests/core/test_*.py
```

`frames.py` holds `OutFrame`, `Scheduled` and the `Schedule` protocol, so `replay.py`, `generator.py` and `engine.py` all depend on it and not on each other.

---

### Task 1: Project scaffold + DBC wrapper and validation

**Files:**
- Create: `pyproject.toml`, `.gitignore`, `src/canbus_mock/__init__.py`, `src/canbus_mock/core/__init__.py`, `src/canbus_mock/core/dbc.py`
- Create: `tests/conftest.py`, `tests/fixtures/test.dbc`, `tests/core/test_dbc.py`

**Interfaces:**
- Produces (`core/dbc.py`):
  - `class DbcError(Exception)`; `class ValidationError(ValueError)`
  - `@dataclass(frozen=True, slots=True) class SignalSpec`: `name: str, unit: str, scale: float, offset: float, length: int, is_signed: bool, allowed_min: float, allowed_max: float, choices: Mapping[int, str], initial: float | None`
    - `resolution -> float` (= `abs(scale)`)
    - `quantize(value: float) -> float`
    - `validate(value: float | str) -> float` (parse → range → quantize; raises `ValidationError` with a human-readable reason)
    - `default() -> float` (`initial` if valid, else 0 clamped into the allowed range)
  - `@dataclass(frozen=True, slots=True) class FrameSpec`: `name: str, frame_id: int, is_extended: bool, length: int, cycle_time_ms: int | None, senders: tuple[str, ...], signals: tuple[SignalSpec, ...]`, plus a private cantools message field (`compare=False, repr=False`)
    - `signal(name) -> SignalSpec` (KeyError)
    - `default_values() -> dict[str, float]`
    - `encode(values: Mapping[str, float]) -> bytes` (raises `ValidationError` on a missing or invalid signal)
  - `class Dbc`: `path: Path`, `frames: tuple[FrameSpec, ...]`, `frame(name) -> FrameSpec` (KeyError), `@classmethod load(path: Path) -> Dbc` (raises `DbcError`)
  - `find_repo_dbc(start: Path) -> Path | None`: walks `start` and its parents for `can-db/CAN_DB.dbc`

- [ ] **Step 1: Scaffold.**
  - `pyproject.toml`: hatchling build, src layout, dependencies as in Tech Stack, `[project.scripts] canbus-mock = "canbus_mock.app:main"`, `[dependency-groups] dev = ["pytest>=8"]`, `[tool.pytest.ini_options] testpaths = ["tests"]`, `[tool.hatch.build.targets.wheel] packages = ["src/canbus_mock"]`.
  - `.gitignore`: `.venv/`, `__pycache__/`, `.pytest_cache/`.
  - `app.py` is created in Task 9; until then the script entry is unused.

- [ ] **Step 2: Add the fixture DBC** `tests/fixtures/test.dbc` (verified to parse with cantools 45). Covers scaled, signed, no-range, enum, 1-bit, extended, DLC-0 and no-cycle cases.

```
VERSION ""

NS_ :

BS_:

BU_: NodeA NodeB

BO_ 256 Motor: 8 NodeA
 SG_ Speed : 0|16@1+ (0.1,0) [0|500] "km/h" Vector__XXX
 SG_ Torque : 16|16@1- (0.5,-10) [0|0] "Nm" Vector__XXX
 SG_ Gear : 32|2@1+ (1,0) [0|3] "" Vector__XXX
 SG_ Enabled : 34|1@1+ (1,0) [0|1] "" Vector__XXX
 SG_ Temp : 40|8@1+ (1,-40) [-40|215] "degC" Vector__XXX

BO_ 2566869221 Charger_OUT: 8 NodeB
 SG_ Voltage : 0|16@1+ (0.1,0) [0|1000] "V" Vector__XXX

BO_ 95 Pedals_END: 0 NodeA

BO_ 300 NoCycle: 2 NodeB
 SG_ Raw : 0|16@1+ (1,0) [0|0] "" Vector__XXX

BA_DEF_ BO_ "GenMsgCycleTime" INT 0 65535;
BA_DEF_DEF_ "GenMsgCycleTime" 0;
BA_ "GenMsgCycleTime" BO_ 256 100;
BA_ "GenMsgCycleTime" BO_ 2566869221 1000;
BA_ "GenMsgCycleTime" BO_ 95 500;
VAL_ 256 Gear 0 "P" 1 "R" 2 "N" 3 "D" ;
```

  `tests/conftest.py` provides the fixtures `test_dbc` (`Dbc.load(FIXTURES / "test.dbc")`), `motor` (`test_dbc.frame("Motor")`) and `FIXTURES`.

- [ ] **Step 3: Write the failing tests** in `tests/core/test_dbc.py`:

```python
def test_frame_metadata(test_dbc):
    c = test_dbc.frame("Charger_OUT")
    assert (c.frame_id, c.is_extended, c.cycle_time_ms) == (0x18FF50E5, True, 1000)
    assert test_dbc.frame("NoCycle").cycle_time_ms is None
    assert test_dbc.frame("Pedals_END").length == 0

def test_allowed_range_uses_dbc_min_max(motor):
    s = motor.signal("Speed")
    assert (s.allowed_min, s.allowed_max) == (0, 500)

def test_allowed_range_falls_back_to_raw_bits(motor, test_dbc):
    t = motor.signal("Torque")          # signed 16 bit, scale .5, offset -10, [0|0] -> no DBC range
    assert (t.allowed_min, t.allowed_max) == (-32768 * 0.5 - 10, 32767 * 0.5 - 10)
    r = test_dbc.frame("NoCycle").signal("Raw")
    assert (r.allowed_min, r.allowed_max) == (0, 65535)

def test_validate_quantizes_to_resolution(motor):
    assert motor.signal("Speed").validate("12.34") == pytest.approx(12.3)

def test_validate_rejects_out_of_range_and_garbage(motor):
    s = motor.signal("Speed")
    for bad in (500.1, -0.1, "abc", "", float("nan")):
        with pytest.raises(ValidationError):
            s.validate(bad)

def test_validate_edge_never_rounds_outside_range(motor):
    assert motor.signal("Speed").validate(499.99) <= 500

def test_enum_choices_and_default(motor):
    g = motor.signal("Gear")
    assert dict(g.choices) == {0: "P", 1: "R", 2: "N", 3: "D"}
    assert motor.signal("Temp").default() == 0      # 0 is inside [-40, 215]

def test_encode_roundtrip_and_dlc0(test_dbc, motor):
    data = motor.encode(motor.default_values() | {"Speed": 12.3})
    assert len(data) == 8 and data[:2] == (123).to_bytes(2, "little")
    assert test_dbc.frame("Pedals_END").encode({}) == b""

def test_encode_missing_signal_raises(motor):
    with pytest.raises(ValidationError):
        motor.encode({"Speed": 1})

def test_repo_dbc_loads():
    path = find_repo_dbc(Path(__file__))
    dbc = Dbc.load(path)
    assert len(dbc.frames) == 117
```

- [ ] **Step 4: Run** `uv run pytest tests/core/test_dbc.py -v` → expect FAIL (import errors).

- [ ] **Step 5: Implement `core/dbc.py`.**
  - Raw range: unsigned `0 … 2^len−1`; signed `−2^(len−1) … 2^(len−1)−1`; physical = raw·scale + offset (swap the bounds if scale < 0).
  - cantools reports DBC `[0|0]` as `minimum=None`. When both bounds are present, intersect them with the raw range.
  - `validate`: parse with `float()` and reject NaN/inf. Range-check with `eps = resolution / 2`. Quantize; if the result falls outside the range, step one resolution back inside.
  - `choices`: `{int(k): str(v) for k, v in sig.choices.items()}`.
  - `encode` calls `message.encode(values, scaling=True, strict=True)` and wraps cantools errors in `ValidationError`.

- [ ] **Step 6: Run** `uv run pytest -v` → all PASS.

- [ ] **Step 7: Commit.** `git add . && git commit -m "feat(canbus-mock): scaffold project and DBC validation core"`

---

### Task 2: Frames and the Schedule protocol

**Files:**
- Create: `src/canbus_mock/core/frames.py`
- Test: `tests/core/test_frames.py`

**Interfaces:**
- Consumes: `FrameSpec.encode`
- Produces (`core/frames.py`):
  - `@dataclass(frozen=True, slots=True) class OutFrame`: `arbitration_id: int, is_extended: bool, data: bytes, name: str, values: Mapping[str, float]`
  - `build_frame(spec: FrameSpec, values: Mapping[str, float]) -> OutFrame`
  - `@dataclass(frozen=True, slots=True) class Scheduled`: `at: float` (seconds on the schedule's own timeline), `frame: OutFrame`, `index: int | None = None` (replay instance index)
  - `class Schedule(Protocol)`: `peek() -> Scheduled | None` (idempotent until `advance`; `None` = finished), `advance() -> None`

- [ ] **Step 1: Write the failing tests:**

```python
def test_build_frame_carries_ids_and_values(test_dbc):
    f = build_frame(test_dbc.frame("Charger_OUT"), {"Voltage": 400.0})
    assert (f.arbitration_id, f.is_extended, f.name) == (0x18FF50E5, True, "Charger_OUT")
    assert f.values == {"Voltage": 400.0} and len(f.data) == 8

def test_build_dlc0_frame(test_dbc):
    assert build_frame(test_dbc.frame("Pedals_END"), {}).data == b""
```

- [ ] **Step 2: Run** `uv run pytest tests/core/test_frames.py -v` → FAIL.
- [ ] **Step 3: Implement `core/frames.py`.** `values` is stored as a read-only `MappingProxyType` copy.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(canbus-mock): OutFrame and Schedule protocol`.

---

### Task 3: Recording loader (CSV/Parquet → instances + Load report)

**Files:**
- Create: `src/canbus_mock/core/recording.py`
- Test: `tests/core/test_recording.py`

**Interfaces:**
- Consumes: `Dbc`, `FrameSpec`, `SignalSpec.validate`, `build_frame`
- Produces:
  - `@dataclass(frozen=True, slots=True) class Instance`: `t_ns: int` (UTC epoch ns), `frame: OutFrame`
  - `@dataclass(frozen=True) class Recording`: `path: Path, instances: tuple[Instance, ...]` (sorted by `t_ns`), `utc_offset: timedelta`, `frame_counts: Mapping[str, int]`; properties `start_ns`, `end_ns`
  - `@dataclass(frozen=True, slots=True) class ReportEntry`: `level: Literal["error", "info"], row: int | None, frame: str, signal: str, reason: str`
  - `@dataclass class LoadReport`: `entries: list[ReportEntry]`, `skipped_instances: int`, `counts() -> dict[str, int]` (keyed by reason)
  - Reason strings (exact): `"unknown frame"`, `"unknown signal"`, `"bad timestamp"`, `"bad value"`, `"out of range"`, `"unit mismatch"` (info level)
  - `class RecordingError(Exception)` (unreadable file, missing column, zero valid instances)
  - `load_recording(path: Path, dbc: Dbc) -> tuple[Recording, LoadReport]`. `row` is the 1-based data-row number, header excluded.

- [ ] **Step 1: Write the failing tests.** Use a `write_csv(tmp_path, rows)` helper that writes the header `timestamp,frame_name,sig_name,sig_val,unit`. Timestamps use the real format `2026-08-19T18:58:43.0668344+02:00`.

```python
def test_groups_rows_into_instances_and_sorts(tmp_path, test_dbc):
    # rows for the NoCycle frame at t=+2s, then t=+1s (out of order)
    rec, rep = load_recording(csv_with([(T0 + 2s, "NoCycle", "Raw", 7), (T0 + 1s, "NoCycle", "Raw", 5)]), test_dbc)
    assert [i.frame.values["Raw"] for i in rec.instances] == [5, 7]
    assert rec.instances[1].t_ns - rec.instances[0].t_ns == 1_000_000_000

def test_keeps_100ns_resolution(...):        # .0668344 vs .0668345 stay distinct and ordered

def test_missing_signal_carries_forward_then_defaults(...):
    # instance 1: Motor with all 5 signals, Speed=10; instance 2: Motor with Torque only
    assert rec.instances[1].frame.values["Speed"] == 10
    # first-ever Motor instance with only Speed -> the other signals use SignalSpec.default()

def test_bad_rows_skip_whole_instance_and_are_reported(...):
    # one instance with Speed=600 (out of range), one row with an unknown frame, one with sig_val "x",
    # one with timestamp "garbage", one valid instance
    assert len(rec.instances) == 1
    assert rep.counts() == {"out of range": 1, "unknown frame": 1, "bad value": 1, "bad timestamp": 1}
    assert rep.entries[0].row is not None

def test_unit_mismatch_is_info_and_value_kept(...):   # Speed with unit "mph" -> instance kept, info entry

def test_mixed_utc_offsets_order_by_instant(...):     # Review Focus 2
    # 10:00:00+02:00 and 09:30:00+01:00 (= 08:30Z, which is later than 08:00Z)
    assert [i.frame.values["Raw"] for i in rec.instances] == [1, 2]
    assert rec.utc_offset == timedelta(hours=2)        # offset of the first valid row in time order

def test_parquet_with_string_and_datetime_timestamps(tmp_path, test_dbc):  # write via polars, both variants

def test_no_valid_instances_raises(...):              # RecordingError

def test_missing_column_raises(...):                  # RecordingError naming the column
```

- [ ] **Step 2: Run** `uv run pytest tests/core/test_recording.py -v` → FAIL.
- [ ] **Step 3: Implement `load_recording`.**
  - Read with `pl.read_csv(path, infer_schema=False)` (all strings) or `pl.read_parquet`, chosen by suffix (`.csv`, `.parquet`, `.pq`).
  - Add a row number column.
  - Parse string timestamps with `str.to_datetime(format="%Y-%m-%dT%H:%M:%S%.f%:z", time_unit="ns", strict=False)` → UTC ns via `.dt.epoch("ns")`. Datetime columns convert directly, with naive datetimes treated as UTC.
  - Take the display offset from the regex `([+-]\d\d:\d\d|Z)$` on the earliest valid string timestamp (zero for datetime columns).
  - Group by `(t_ns, frame_name)` and sort by `t_ns`. Walk the instances in order, keeping a `last_values[frame]` dict that is updated only from instances that are kept.

- [ ] **Step 4: Run** → PASS. Also run a smoke test against the sample file if present: `uv run python -c "…load_recording(Path.home()/'Pobrane/silniki-wariujo.csv', Dbc.load(find_repo_dbc(Path.cwd())))…"` → expect 2473 instances and an empty error report.
- [ ] **Step 5: Commit** `feat(canbus-mock): recording loader with load report`.

---

### Task 4: Replay schedule

**Files:**
- Create: `src/canbus_mock/core/replay.py`
- Test: `tests/core/test_replay.py`

**Interfaces:**
- Consumes: `Recording`, `Instance`, `Scheduled`
- Produces:
  - `MIN_LOOP_PERIOD_S = 0.001`
  - `@dataclass(frozen=True) class ReplayFilter`: `start_ns: int | None = None, end_ns: int | None = None` (inclusive), `frames: frozenset[str] | None = None` (`None` = all)
  - `class ReplaySchedule(Schedule)`: `__init__(recording, flt: ReplayFilter = ReplayFilter(), cycle: bool = False, loop_gap_s: float = 0.0)`
    - properties `total`, `position` (index of the next instance to send, in the filtered list), `loop` (completed loops)
    - `instance(index) -> Instance`; `seek(index)` (clamped to `0..total`); `peek()`, `advance()`
  - `at` for filtered index `i` in loop `k` = `(t_i − t_0)/1e9 + k·max(span + loop_gap_s, MIN_LOOP_PERIOD_S)`
  - `Scheduled.index` = filtered index

- [ ] **Step 1: Write the failing tests** using a small `Recording` built in-test (instances at 0 s, 0.5 s, 2 s for frames A, B, A):

```python
def test_timeline_matches_recorded_gaps(rec):
    s = ReplaySchedule(rec)
    ats = drain_ats(s)              # peek/advance until None
    assert ats == [0.0, 0.5, 2.0]

def test_frame_and_time_filters(rec):
    assert drain_names(ReplaySchedule(rec, ReplayFilter(frames=frozenset({"A"})))) == ["A", "A"]
    assert ReplaySchedule(rec, ReplayFilter(start_ns=T0 + 400ms, end_ns=T0 + 1s)).total == 1

def test_peek_is_idempotent_until_advance(rec): ...

def test_cycle_continues_with_loop_gap(rec):
    s = ReplaySchedule(rec, cycle=True, loop_gap_s=0.25)
    assert take_ats(s, 4) == [0.0, 0.5, 2.0, 2.25] and s.loop == 1

def test_cycle_zero_span_respects_min_loop_period(single_instance_rec):   # Review Focus 1
    assert take_ats(ReplaySchedule(single_instance_rec, cycle=True), 3) == [0.0, 0.001, 0.002]

def test_seek_and_end_without_cycle(rec):
    s = ReplaySchedule(rec); s.seek(2)
    assert s.peek().index == 2 and s.peek().at == 2.0
    s.advance(); assert s.peek() is None and s.position == 3

def test_empty_filter_total_zero(rec):
    assert ReplaySchedule(rec, ReplayFilter(frames=frozenset())).peek() is None
```

- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** Compute the filtered list of instance indices once in `__init__`, using `bisect` on `t_ns` for the time bounds. **Step 4: Run** → PASS. **Step 5: Commit** `feat(canbus-mock): replay schedule with filters and cycle`.

---

### Task 5: Value sources and generator schedules

**Files:**
- Create: `src/canbus_mock/core/values.py`, `src/canbus_mock/core/generator.py`
- Test: `tests/core/test_values.py`, `tests/core/test_generator.py`

**Interfaces:**
- Consumes: `SignalSpec`, `FrameSpec`, `build_frame`, `Scheduled`, `Schedule`
- Produces (`values.py`):
  - `@dataclass(frozen=True, slots=True) class Constant: value: float`; `class Random: lo: float, hi: float`; `ValueSource = Constant | Random`
  - `make_constant(spec, value: float | str) -> Constant`; `make_random(spec, lo: float | str, hi: float | str) -> Random` (`ValidationError` if lo > hi, out of range, or an enum with no named value in `[lo, hi]`)
  - `default_source(spec) -> Constant` (= `spec.default()`)
  - `draw(source, spec, rng: random.Random) -> float`: Random draws a uniform integer raw step in `[ceil((lo−off)/scale), floor((hi−off)/scale)]` (with the bounds handled for negative scale); for enums, a uniform pick among the choice keys inside `[lo, hi]`
- Produces (`generator.py`):
  - `DEFAULT_PERIOD_S = 1.0`; `Mode = Literal["periodic", "sequential", "random"]`
  - `@dataclass(frozen=True, slots=True) class FramePlan`: `spec: FrameSpec, sources: Mapping[str, ValueSource], period_s: float`; `with_source(name, source) -> FramePlan`; `with_period(period_s) -> FramePlan` (raises `ValidationError` if ≤ 0); property `faster_than_dbc -> bool`
  - `default_plan(spec) -> FramePlan` (period = `cycle_time_ms/1000` or `DEFAULT_PERIOD_S`)
  - `render(plan, rng) -> OutFrame`
  - `@dataclass(frozen=True) class GeneratorConfig`: `mode: Mode = "periodic", order: tuple[str, ...] = (), gap_s: float = 0.01, repeat: bool = True, count: int = 100`
  - `class LivePlans`: wraps `dict[str, FramePlan]`; `__getitem__`, `__contains__`, `set(name, plan)` (a single dict item assignment, so it is atomic for the engine thread), `items()`
  - `make_schedule(config, plans: LivePlans, rng: random.Random) -> Schedule`. Raises `ValueError` if `config.order` is empty.
    - `PeriodicSchedule`: heap of `(at, seq, name)`, all frames start at `at=0` in order. After `advance`, re-push at `at + plans[name].period_s`, read live.
    - `SequentialSchedule`: `at = n·gap_s` over `order`; stops after one pass unless `repeat`.
    - `RandomSchedule`: `at = n·gap_s`, uniform frame pick; stops after `count` unless `repeat`.
    - All three render the frame at `peek` time and cache it until `advance`.

- [ ] **Step 1: Write the failing tests:**

```python
def test_make_constant_validates(motor):
    with pytest.raises(ValidationError): make_constant(motor.signal("Speed"), 600)
    assert make_constant(motor.signal("Speed"), "1.26").value == pytest.approx(1.3)

def test_make_random_rejects_inverted_and_out_of_range(motor):
    for lo, hi in ((5, 1), (-1, 5), (0, 501)):
        with pytest.raises(ValidationError): make_random(motor.signal("Speed"), lo, hi)

def test_random_draws_are_quantized_and_in_bounds(motor):
    s = motor.signal("Speed"); r = make_random(s, 1, 2); rng = random.Random(1)
    vals = {draw(r, s, rng) for _ in range(500)}
    assert min(vals) >= 1 and max(vals) <= 2 and all(abs(v * 10 - round(v * 10)) < 1e-9 for v in vals)
    assert len(vals) == 11                      # every step 1.0, 1.1, ... 2.0 is reachable

def test_enum_random_picks_named_values_and_rejects_empty(motor):   # Review Focus 5
    g = motor.signal("Gear")
    assert {draw(make_random(g, 1, 2), g, random.Random(0)) for _ in range(100)} == {1, 2}

def test_periodic_interleaves_by_period(test_dbc):
    # Motor 0.1 s, Charger_OUT 1.0 s -> first 12 sends: Motor x11 + Charger x1 at t=0, ...
    ats = take(make_schedule(GeneratorConfig(order=("Motor", "Charger_OUT")), plans, rng), 12)
    assert [a for a, n in ats if n == "Charger_OUT"] == [0.0]
    assert [round(a, 6) for a, n in ats if n == "Motor"][:3] == [0.0, 0.1, 0.2]

def test_periodic_period_change_applies_on_next_send(...):
    # after the first Motor send, plans.set("Motor", plan.with_period(0.5)) -> next Motor at 0.5

def test_sequential_order_and_repeat_off(...):
    assert names(cfg(mode="sequential", order=("NoCycle", "Motor"), repeat=False)) == ["NoCycle", "Motor"]
    # ats == [0.0, 0.01]

def test_random_count_when_repeat_off(...):   # exactly count frames, then peek() is None

def test_live_source_swap_changes_next_render(...):  # set Constant 5 -> next Motor frame has Speed 5

def test_faster_than_dbc_flag(motor):
    assert default_plan(motor).with_period(0.05).faster_than_dbc
    assert not default_plan(test_dbc.frame("NoCycle")).with_period(0.001).faster_than_dbc  # no DBC cycle -> never warns
```

- [ ] **Step 2: Run** → FAIL. **Step 3: Implement** `values.py`, then `generator.py`. **Step 4: Run** → PASS. **Step 5: Commit** `feat(canbus-mock): value sources and generator schedules`.

---

### Task 6: Send engine, SocketCAN sink, interface discovery, bus load

**Files:**
- Create: `src/canbus_mock/core/engine.py`, `src/canbus_mock/core/bus.py`, `src/canbus_mock/core/busload.py`
- Test: `tests/core/test_engine.py`, `tests/core/test_bus.py`, `tests/core/test_busload.py`

**Interfaces:**
- Consumes: `Schedule`, `Scheduled`, `OutFrame`
- Produces (`engine.py`):
  - `LATE_THRESHOLD_S = 0.001`
  - `class SendError(Exception)`; `class Sink(Protocol)`: `send(frame: OutFrame) -> None`
  - `class Clock(Protocol)`: `now() -> float`, `wait_until(deadline: float, cancel: threading.Event) -> bool` (False if cancelled)
  - `class MonotonicClock`: `SPIN_S = 0.001`. It sleeps in ≤ 50 ms slices (so cancel is noticed) until `deadline − SPIN_S`, then spins on `time.perf_counter()`.
  - `@dataclass(frozen=True, slots=True) class TxRecord`: `t: float, frame: OutFrame, index: int | None, late_s: float, error: str | None`
  - `@dataclass class Stats`: `sent: int = 0, late: int = 0, errors: int = 0`
  - `class SendEngine`: `__init__(clock: Clock | None = None, log_size: int = 20_000)`
    - `running: bool`, `finished: bool` (the last run ended because the schedule ran out), `stats: Stats`
    - `start(schedule, sink, speed: float = 1.0)`: spawns a daemon thread; raises `RuntimeError` if already running
    - `stop()`: sets cancel and joins; safe if already stopped
    - `drain() -> list[TxRecord]`
    - `run(schedule, sink, speed=1.0)`: the loop itself, on the calling thread (the thread target, also used by tests)
  - Loop (this algorithm is fixed):

```python
anchor_t = clock.now(); anchor_at = None
while not cancel.is_set():
    item = schedule.peek()
    if item is None: finished = True; break
    if anchor_at is None: anchor_at = item.at      # first frame of every run goes out immediately
    deadline = anchor_t + (item.at - anchor_at) / speed
    if not clock.wait_until(deadline, cancel): break   # cancelled: item stays un-advanced
    now = clock.now(); late = max(0.0, now - deadline)
    try: sink.send(item.frame); err = None
    except SendError as e: err = str(e); stats.errors += 1
    else: stats.sent += 1
    if late > LATE_THRESHOLD_S: stats.late += 1
    records.append(TxRecord(now, item.frame, item.index, late, err))
    schedule.advance()
```

- Produces (`bus.py`):
  - `@dataclass(frozen=True) class Interface: name: str, up: bool`
  - `list_interfaces(sys_net: Path = Path("/sys/class/net")) -> list[Interface]`: keeps entries whose `type` file is `280` (ARPHRD_CAN, which covers can* and vcan*); `up = int(flags, 16) & 0x1` (vcan reports operstate `unknown`, so flags are used instead); sorted by name
  - `class SocketCanSink(Sink)`: `__init__(channel: str)` opens `can.Bus(interface="socketcan", channel=channel)` and wraps failures in `SendError`; `send` builds `can.Message(arbitration_id=…, is_extended_id=…, data=…, dlc=len(data))` and wraps `can.CanError`/`OSError` in `SendError`; `close()`
- Produces (`busload.py`):
  - `DEFAULT_BITRATE = 500_000`
  - `frame_bits(dlc: int, extended: bool) -> int`: worst-case stuffing, including the 3-bit interframe space. Standard: `8n + 47 + (34 + 8n − 1)//4`; extended: `8n + 67 + (54 + 8n − 1)//4`
  - `load_percent(frames: Iterable[tuple[int, bool, float]], bitrate: int) -> float` (each tuple is `dlc, extended, hz`)
  - `load_level(percent: float) -> Literal["ok", "warn", "error"]`

- [ ] **Step 1: Write the failing tests.** Use a `FakeClock` defined in `tests/core/test_engine.py`, whose `wait_until` jumps `now` to the deadline and returns `not cancel.is_set()`, and a `ListSink`.

```python
def test_sends_at_recorded_offsets_scaled_by_speed():
    eng = SendEngine(FakeClock(start=100.0)); sink = ListSink()
    eng.run(ListSchedule([0.0, 0.5, 2.0]), sink, speed=2.0)
    assert [r.t for r in eng.drain()] == [100.0, 100.25, 101.0] and eng.finished

def test_first_frame_goes_out_immediately_even_if_at_is_late_in_timeline():
    eng.run(ListSchedule([5.0, 6.0]), sink)          # clock start 0
    assert [r.t for r in eng.drain()] == [0.0, 1.0]

def test_late_sends_counted_but_sent(): # FakeClock with lag=0.002 per wait -> stats.late == n, all sent

def test_send_errors_counted_and_loop_continues():   # Review Focus 3
    eng.run(ListSchedule([0, 0.1, 0.2]), FailingSink())
    assert eng.stats.errors == 3 and eng.stats.sent == 0 and all(r.error for r in eng.drain())

def test_stop_interrupts_and_leaves_item_unadvanced():
    # real MonotonicClock, schedule [0, 60] -> start(), wait for first record, stop() returns < 0.2 s,
    # schedule.peek().at == 60 (not advanced)

def test_list_interfaces_reads_fake_sysfs(tmp_path):
    # vcan0: type 280, flags 0x1 -> up; can1: 280, 0x0 -> down; eth0: type 1 -> excluded
    assert list_interfaces(tmp_path) == [Interface("can1", False), Interface("vcan0", True)]

def test_frame_bits():
    assert frame_bits(8, False) == 135 and frame_bits(8, True) == 160 and frame_bits(0, False) == 55

def test_load_and_levels():
    assert load_percent([(8, False, 1000)], 500_000) == pytest.approx(27.0)
    assert [load_level(p) for p in (69.9, 70, 100, 100.1)] == ["ok", "warn", "warn", "error"]
```

- [ ] **Step 2: Run** → FAIL. **Step 3: Implement** the three modules. **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(canbus-mock): send engine, socketcan sink, bus load`.

---

### Task 7: Generator profiles (JSON)

**Files:**
- Create: `src/canbus_mock/core/profiles.py`
- Test: `tests/core/test_profiles.py`

**Interfaces:**
- Consumes: `GeneratorConfig`, `FramePlan`, `default_plan`, `make_constant`, `make_random`, `Dbc`
- Produces:
  - `PROFILE_VERSION = 1`
  - `save_profile(path: Path, config: GeneratorConfig, plans: Mapping[str, FramePlan]) -> None`
  - `load_profile(path: Path, dbc: Dbc) -> tuple[GeneratorConfig, dict[str, FramePlan], list[str]]`; the list holds per-entry error messages. `ValueError` only for unreadable JSON or a wrong version.
  - Format (exact keys):

```json
{"version": 1, "mode": "periodic", "order": ["Motor"], "gap_ms": 10, "repeat": true, "count": 100,
 "frames": {"Motor": {"period_ms": 100,
   "signals": {"Speed": {"kind": "constant", "value": 12.5}, "Torque": {"kind": "random", "min": -5, "max": 5}}}}}
```

- [ ] **Step 1: Write the failing tests:** a round-trip equality test (config and plans). Plus, for Review Focus 4: a profile with an unknown frame `"Gone"`, an unknown signal `"Motor.Nope"`, and `Speed` constant 900. The result: `Motor` loads, with `Speed` reverted to its default source and every other entry intact; `"Gone"` is dropped from `order`; and `len(errors) == 3`, with each message naming its entry. **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** → PASS. **Step 5: Commit** `feat(canbus-mock): generator profiles`.

---

### Task 8: Theme, fonts, CRT overlay, settings dialog, snapshot tool

**Required sub-skill:** `frontend-design:frontend-design` (load it before writing QSS). The bar is "pristine and professional": aligned grids, consistent 4-px spacing scale, no default-Qt look left anywhere.

**Files:**
- Create: `src/canbus_mock/gui/__init__.py`, `gui/theme.py`, `gui/crt.py`, `gui/settings_dialog.py`, `gui/snapshot.py`, `gui/resources/fonts/*`

**Interfaces:**
- Produces (`theme.py`):
  - `BACKGROUND = "#0a0a0a"`; `PRESETS = {"Off-white": "#d6d3c4", "P1 green": "#33ff66", "P3 amber": "#ffb000"}`; `DEFAULT_PHOSPHOR = PRESETS["Off-white"]`
  - `@dataclass(frozen=True) class Theme`: `phosphor: str = DEFAULT_PHOSPHOR, crt: bool = True`
  - `shade(theme, level: float) -> QColor`: linear RGB mix between `BACKGROUND` (0.0) and phosphor (1.0). Named levels: `TEXT=1.0, DIM=0.62, DISABLED=0.38, BORDER=0.28, HOVER=0.12, PANEL=0.05`
  - `build_qss(theme) -> str`; `apply_theme(app: QApplication, theme) -> None` (palette + QSS + font)
  - `load_fonts() -> str` (family name)
  - State styling via dynamic property `state`: `"warn"` → background `shade(0.35)`, text BACKGROUND; `"error"` → background phosphor, text BACKGROUND. Every widget that sets `state` re-polishes itself (`style().unpolish/polish`).
  - `blink(widget, times: int = 3, interval_ms: int = 120)`: toggles `state` between `"error"` and `""`, ending on `"error"`.
- Produces (`crt.py`): `class CrtOverlay(QWidget)`: child of the central widget; `WA_TransparentForMouseEvents`, `WA_NoSystemBackground`; tracks the parent's size via an event filter. It paints a cached tiled scanline pixmap (1-px line every 3 px at alpha 22, in BACKGROUND colour) plus a soft vignette, and the pixmap is rebuilt only on resize. `set_enabled(bool)`. Glow = a `QGraphicsDropShadowEffect` (phosphor colour, blur 10, offset 0) applied **only** to section headers and the big status readouts, never to tables.
- Produces (`settings_dialog.py`): `SettingsDialog(theme, bitrate, parent)` with preset swatch buttons, "Custom…" (`QColorDialog`), CRT checkbox and bitrate combo (125k/250k/500k/1M, editable); `result_values() -> tuple[Theme, int]`.
- Produces (`snapshot.py`): `python -m canbus_mock.gui.snapshot OUT.png [--mode replay|generator] [--recording PATH] [--phosphor HEX]`. It forces `QT_QPA_PLATFORM=offscreen`, builds `MainWindow` at 1440×900, processes events and calls `grab().save(OUT)`. Agents use it to look at the UI.

- [ ] **Step 1: Download the fonts** from `https://raw.githubusercontent.com/google/fonts/main/ofl/ibmplexmono/` (`IBMPlexMono-Regular.ttf`, `-Medium.ttf`, `-Bold.ttf`, `OFL.txt`) into `gui/resources/fonts/`. Check that each `.ttf` is > 50 kB and `file` reports TrueType.
- [ ] **Step 2: Implement** `theme.py`, `crt.py` and `settings_dialog.py`. QSS covers every widget class used later: QMainWindow, QToolBar, QToolButton, QPushButton, QLineEdit, QSpinBox/QDoubleSpinBox, QComboBox (+ popup), QCheckBox, QRadioButton, QTableView/QTreeView/QHeaderView, QScrollBar, QSlider, QProgressBar, QSplitter handle, QDockWidget title, QStatusBar, QMenu, QToolTip, QTabBar, QDialog.
  - Selection = reverse video.
  - Section headers are `QLabel[role="section"]`, rendered uppercase as `[ TITLE ]`.
  - Inputs use the phosphor colour for the caret, at 2 px width (`QLineEdit` has no block caret; use `cursorWidth` via a small `QLineEdit` subclass if needed).
- [ ] **Step 3: Verify.** The snapshot tool can only run once MainWindow exists (Task 9). For now, `uv run python -c "from canbus_mock.gui.theme import build_qss, Theme; print(len(build_qss(Theme())))"` must print a non-zero length, and `uv run pytest` must stay green.
- [ ] **Step 4: Commit** `feat(canbus-mock): retro monochrome theme, CRT overlay, settings`.

---

### Task 9: Main window, shared widgets, bus log, app entry

**Files:**
- Create: `src/canbus_mock/app.py`, `gui/main_window.py`, `gui/bus_log.py`, `gui/widgets/frame_checklist.py`
- Modify: `AGENTS.md` (add the snapshot command under Commands)

**Interfaces:**
- Consumes: `SendEngine`, `SocketCanSink`, `list_interfaces`, `Dbc`, `find_repo_dbc`, `load_percent`, `load_level`, `frame_bits`, theme API, `CrtOverlay`, `SettingsDialog`
- Produces:
  - `class ModeView(QWidget)`, the base class both views implement:
    - `build_schedule() -> Schedule | None` (None after reporting why on the status bar)
    - `speed() -> float`
    - `set_run_state(state: Literal["stopped", "running", "paused"])` (locks the structural controls per SPEC *Live edits*)
    - `on_records(records: list[TxRecord])`
    - `on_finished()`
    - `estimated_load(bitrate: int) -> float | None`
    - `set_dbc(dbc: Dbc)`
    - `save_state(s: QSettings)` / `restore_state(s: QSettings)`
    - signal `status(level: str, text: str)`
  - `class FrameChecklist(QWidget)`: `set_items(items: list[ChecklistItem])`, where `ChecklistItem(name: str, id_text: str, count: int | None, group: str | None)`; it groups when `group` is set. Methods `checked() -> list[str]`, `set_checked(names)`, `set_locked(bool)`; signal `changed`. Search box plus ALL / NONE / INVERT buttons.
  - `class BusLogModel(QAbstractTableModel)`: ring buffer of 5 000 rows; `append(records)` handles a batch with a single `beginInsertRows`/`beginRemoveRows` pair. Columns: TIME, ID (`%03X` or `%08X` + `x` for extended), FRAME, DLC, DATA (spaced hex), SIGNALS (`name=value` joined). `BusLogDock(QDockWidget)` holds the model plus PAUSE / CLEAR buttons, a filter `QLineEdit` (via a `QSortFilterProxyModel` on FRAME+SIGNALS) and counters FPS / SENT / LATE / ERR.
  - `MainWindow(QMainWindow)`: `__init__(settings: QSettings, dbc_path: Path | None)`
- Layout (fixed by this plan):

```
┌ TOOLBAR ──────────────────────────────────────────────────────────────────────────────────┐
│ [ REPLAY | GENERATOR ]  ▶ PLAY  ❚❚ PAUSE  ■ STOP │ IFACE [vcan0 ▾] ⟳ ● UP │ DBC CAN_DB.dbc [OPEN] [RELOAD] │ ⚙ │
├───────────────────────────────────────────────────────────────────────────────────────────┤
│ QStackedWidget: ReplayView | GeneratorView                                                │
├ [ BUS LOG ] dock (bottom, closable via View menu) ────────────────────────────────────────┤
└ STATUS: ● STOPPED · 0 fps · SENT 0 · LATE 0 · ERR 0 · BUS LOAD 0.0 % · last message ──────┘
```

- Behaviour:
  - **Mode buttons:** a two-button exclusive segmented control, disabled unless stopped. PAUSE is visible only in REPLAY.
  - **Locked unless stopped:** the iface combo and the DBC OPEN/RELOAD buttons. RELOAD and OPEN call `view.set_dbc` on both views. On `DbcError`, show `ERR` and keep the old DBC.
  - **Play:** `view.build_schedule()`, open `SocketCanSink(iface)` (on failure: `ERR` + blink on the iface combo, stay stopped), then `engine.start`.
  - **Stop:** `engine.stop()`, close the sink, `view.set_run_state("stopped")`. Pause/seek semantics belong to ReplayView (Task 10).
  - **Drain timer:** a 33 ms `QTimer` drains the engine and feeds the bus log and `view.on_records`, updating the counters, the fps and the measured bus load (Σ `frame_bits` over the last 1 s / bitrate). When the engine reports `finished` and is no longer running, it calls the stop path plus `view.on_finished()`.
  - **Interface:** a 2 s `QTimer` refreshes the up/down light while stopped. If no interfaces are found, the combo shows the hint "no CAN iface — run sudo scripts/setup-vcan.sh".
  - **Session:** `QSettings("ekoenergia", "canbus-mock")` saves geometry/state, iface, mode, dbc path, theme, CRT and bitrate on close, and restores them in `__init__`.
  - **`app.py` `main()`:** `QApplication`, `apply_theme`, resolve the DBC (stored path → `find_repo_dbc(Path.cwd())` → `find_repo_dbc(Path(__file__))`). On `DbcError`, show a critical dialog with an OPEN button. Show the window.
  - For this task, each mode is a placeholder `ModeView` subclass.

- [ ] **Step 1: Implement** the files above.
- [ ] **Step 2: Verify** with `uv run python -m canbus_mock.gui.snapshot /tmp/…/scratchpad/main.png`, then Read the PNG:
  - no default-Qt grey;
  - all text in IBM Plex Mono;
  - scanlines visible but subtle;
  - toolbar items aligned on one baseline.
  Repeat with `--phosphor #33ff66`.
- [ ] **Step 3: Manual check.** `sudo ./scripts/setup-vcan.sh` (ask the user to run it if no sudo is available), then `uv run canbus-mock`: the iface light shows UP for vcan0.
- [ ] **Step 4:** `uv run pytest` is still green. **Commit** `feat(canbus-mock): main window, bus log, app entry`.

---

### Task 10: Replay view

**Files:**
- Create: `gui/replay_view.py`, `gui/widgets/range_slider.py`
- Modify: `gui/main_window.py` (replace the placeholder)

**Interfaces:**
- Consumes: `load_recording`, `Recording`, `LoadReport`, `ReplayFilter`, `ReplaySchedule`, `FrameChecklist`, `ModeView`
- Produces:
  - `RangeSlider(QWidget)`: two handles over `int` positions (ms since recording start); signals `rangeChanged(lo, hi)`; keyboard support (arrows move the focused handle).
  - `ReplayView(ModeView)`
- Layout (left panel 340 px fixed in a splitter, centre fills):

```
[ SOURCE ]      path ……………… [OPEN…]   2 473 inst · 22 frames · 00:01:42.827 · [!] 3 SKIPPED [REPORT]
[ TIME WINDOW ] FROM [18:58:04.585]  TO [18:59:47.412]   ══●━━━━━━━━━━━●══
[ FRAMES ]      FrameChecklist (counts = instances per frame)
[ PLAYBACK ]    SPEED [1x ▾]  [■] CYCLE  GAP [0] ms  LOOP 0
centre:  INSTANCE 1 234 / 2 473 · 18:58:43.066  ━━━━━━━●━━━━━━━━━  [■] FOLLOW
         table: #, TIME (HH:MM:SS.mmm.µµµ), ID, FRAME, DATA, SIGNALS
```

- Behaviour:
  - **Loading:** load in a `QThreadPool` worker; show `LOADING…` and disable the controls. On `RecordingError`: `ERR` status and a blink on the path field.
  - **Load report:** REPORT opens a dialog listing the `LoadReport` entries (row, level, frame, signal, reason) with per-reason totals.
  - **Time fields:** use the recording's `utc_offset` and are validated (`HH:MM:SS.mmm`, inside the file span, from ≤ to; otherwise rejected with `[X]` and the previous value restored). They stay two-way synced with the RangeSlider. A date prefix appears if the span crosses midnight.
  - **Filters, speed, cycle and gap** are locked unless stopped. Any filter change rebuilds the `ReplaySchedule` and the table model (the table shows the filtered instances), and the total updates immediately.
  - **View state machine:**
    - PLAY from stopped: `build_schedule` returns the current schedule (position preserved).
    - PAUSE: MainWindow calls `engine.stop()` but keeps the schedule; state → paused.
    - STOP: `engine.stop()`, `schedule.seek(0)`, state → stopped.
    - The seek bar is draggable only when paused or stopped and calls `schedule.seek`.
  - **`on_records`:** use the last record's `index` to set the progress, label and highlighted row, scrolling to it if FOLLOW is on. Loop count comes from `schedule.loop`.
  - **`estimated_load`:** instances in the filtered set per second of span × `frame_bits`. Shown before running.
  - **Persisted:** last file, filters (frame names, window), speed, cycle, gap.
  - Play with `total == 0` → `WARN` "no instances in filter", stay stopped.

- [ ] **Step 1: Implement.**
- [ ] **Step 2: Verify** with `uv run python -m canbus_mock.gui.snapshot …/replay.png --recording ~/Pobrane/silniki-wariujo.csv` (if present; otherwise generate a fixture CSV with ~200 rows from `tests/fixtures/test.dbc`) and Read the PNG.
- [ ] **Step 3: Manual end-to-end on vcan0.**
  - Play the sample with `candump -td vcan0` in a second terminal. Deltas must match the recording; spot-check 5 consecutive gaps against the table times, within 0.5 ms.
  - Exercise pause/seek/resume, Cycle with gap, a frame filter and the 18:58:30–18:58:40 time filter.
- [ ] **Step 4: Commit** `feat(canbus-mock): replay view`.

---

### Task 11: Generator view

**Files:**
- Create: `gui/generator_view.py`, `gui/widgets/signal_editor.py`
- Modify: `gui/main_window.py` (replace the placeholder)

**Interfaces:**
- Consumes: `LivePlans`, `FramePlan`, `default_plan`, `GeneratorConfig`, `make_schedule`, `make_constant`, `make_random`, `ValidationError`, `save_profile`, `load_profile`, `FrameChecklist`, `blink`, `ModeView`
- Produces:
  - `SignalEditorModel(QAbstractTableModel)`, bound to one frame name and a `LivePlans`. Columns: SIGNAL, UNIT, SOURCE (`CONST` / `RAND`), VALUE, MIN, MAX, ALLOWED (`0 … 500 · step 0.1`).
    - `setData` calls `make_constant` / `make_random`. On `ValidationError` it returns False, emits `rejected(row, column, message)` and leaves the plan unchanged. On success it calls `plans.set(name, plan.with_source(...))`, and the change is live.
  - `SignalEditorDelegate`: a combo box of `"<key> <name>"` for enum VALUE cells; a 0/1 toggle for 1-bit signals; a `QLineEdit` elsewhere. MIN/MAX are disabled for CONST, and VALUE is disabled for RAND.
  - `GeneratorView(ModeView)`
- Layout:

```
left 340 px: [ FRAMES ] FrameChecklist grouped by sender node (DBC frames)
             [ SCHEDULE ] (●PERIODIC ○SEQUENTIAL ○RANDOM)  GAP [10] ms  [■] REPEAT  COUNT [100]
                          EST. BUS LOAD 23.4 %   (state warn/error per load_level)
             [ PROFILE ]  [SAVE…] [LOAD…]
centre (vertical splitter):
  [ SELECTED FRAMES ] table: #, ID, FRAME, DLC, DBC CYCLE, PERIOD ms (editable), FLAG ([!] FASTER THAN DBC / NO DBC CYCLE)
                      drag-reorder enabled only in SEQUENTIAL
  [ SIGNALS · <frame> ] signal editor for the selected-frames row under the cursor
```

- Behaviour:
  - **Plans:** checking a frame adds it to the order, creating a `default_plan` if absent. Unchecking removes it from the order but keeps the plan, so edits survive.
  - **Validation:** PERIOD edits go through `with_period` and are live. A rejection anywhere → the cell gets `[X]` + blink, the tooltip shows the reason, and the status reads `ERR <signal>: <reason>`.
  - **Locked while running:** checklist, scheduling mode, gap, repeat, count, reorder, profile LOAD.
  - **Start:** with an empty order → `WARN` "select at least one frame". `build_schedule` passes `GeneratorConfig` + plans to `make_schedule(…, random.Random())`.
  - The estimated load updates on every change: periodic = Σ 1/period; sequential/random = 1/gap spread over the selection.
  - **Profile load** shows the returned error list in a dialog (`WARN` if non-empty), then applies the config and plans. Persist the last profile path, plus the current config and plans as a profile JSON in QSettings under `generator/state`.

- [ ] **Step 1: Implement.**
- [ ] **Step 2: Verify** with `uv run python -m canbus_mock.gui.snapshot …/generator.png --mode generator` and Read it.
- [ ] **Step 3: Manual end-to-end on vcan0** with `candump -td vcan0`:
  - PERIODIC with Pedals_NODE + SafeState_NODE at their DBC cycles (check the deltas);
  - change a CONST value mid-run (it shows up in candump);
  - type an out-of-range value (rejected, no crash);
  - SEQUENTIAL repeat off (one pass, then auto-stop);
  - RANDOM count 20 (exactly 20 frames);
  - save, reload and restart the profile.
- [ ] **Step 4: Commit** `feat(canbus-mock): generator view`.

---

### Task 12: Final verification and docs sync

**Files:**
- Modify: `AGENTS.md`, `docs/ARCHITECTURE.md`, `README.md` (only where the implementation diverged from them)

- [ ] **Step 1:** `uv run pytest -v` → all green. Paste the summary line into the report.
- [ ] **Step 2: Timing check.** Replay the sample CSV on vcan0 at 1× with `candump -L vcan0 > …/scratchpad/cap.log`. Compare the capture's inter-frame deltas with the recording's deltas using a one-off script in the scratchpad (not committed). Report the p50/p99/max of |error|. Target: p99 < 0.5 ms. Report the measured value honestly either way.
- [ ] **Step 3:** Snapshots of both modes in all three presets. Read them and fix any misalignment, clipped text or non-themed widget.
- [ ] **Step 4: Docs sync.** Check that ARCHITECTURE's module tables and pipeline section still match the code as built, and that AGENTS.md lists the snapshot command. Remove anything stale.
- [ ] **Step 5: Commit** `docs(canbus-mock): sync docs with implementation`. Then hand off via `superpowers:finishing-a-development-branch`.
