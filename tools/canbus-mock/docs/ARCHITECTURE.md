# canbus-mock — architecture

How the code is organised and why. Behaviour lives in [SPEC.md](SPEC.md); this file covers structure, threading and invariants.

## Layers

```
src/canbus_mock/
  core/        pure Python domain: no Qt imports, fully unit-tested
  gui/         PySide6 views, models, theme; thin glue over core
  app.py       entry point (`canbus-mock` script): builds core objects, wires the GUI
```

`core` imports from `cantools`, `polars` and the standard library only. `gui` may import `core`; `core` never imports `gui` or `PySide6`. This boundary is what keeps the logic testable without a display, so guard it in review.

### core modules

| Module | Owns |
|---|---|
| `dbc.py` | Loading the DBC; `SignalSpec`: allowed range, resolution, quantise, `validate(value) -> float \| ValidationError`. The one place range rules live (REPLAY, GENERATOR and profiles all call it). |
| `frames.py` | `OutFrame` (arbitration id, extended flag, data bytes, frame name, decoded values); `build_frame`; `Scheduled` and the `Schedule` protocol. Replay, generator and engine depend on this module, not on each other. |
| `recording.py` | Reading CSV/Parquet with polars → grouping rows into frame instances → sort → carry-forward → encode → `Recording` + `LoadReport`. |
| `replay.py` | `ReplaySchedule`: applies time/frame filters, speed, cycle and loop gap; supports seek and position reporting. |
| `values.py` | Signal value sources: `Constant`, `Random` (quantised, enum-aware). Immutable. |
| `generator.py` | `GeneratorConfig` and the three schedules: `PeriodicSchedule`, `SequentialSchedule`, `RandomSchedule`. |
| `engine.py` | `SendEngine`: the send thread, the deadline loop, counters, `error` (an unexpected exception ends the run instead of killing the thread silently). Start/stop only. Depends only on the `Schedule`, `Sink` and `Clock` protocols. |
| `bus.py` | `SocketCanSink`: a raw `AF_CAN` socket plus one `struct.pack` per frame (`pack_frame`, ~2 µs vs ~9 µs through python-can); interface discovery from `/sys/class/net`. |
| `busload.py` | Frame bit-length estimate (incl. worst-case stuffing) and load %. |
| `profiles.py` | GENERATOR profile JSON (de)serialisation, validated entry by entry. The string API (`dumps_profile`/`loads_profile`) also stores the session's generator state in QSettings. |

### gui modules

| Module | Owns |
|---|---|
| `mode_view.py` | `ModeView`: the contract MainWindow drives (`build_schedule`, `set_run_state`, `reset`, `on_records`, …) and the shared `section`/`hint`/`panel` helpers. |
| `main_window.py` | Window, toolbar (run controls, interface, DBC), mode switcher, docks, status bar, session restore (`QSettings`). |
| `replay_view.py` | File loading, Load report and Frames dialogs, time window, instance table, seek bar, speed/cycle controls. |
| `generator_view.py` | Frame list and order, scheduling controls, per-frame period, profiles. |
| `widgets/signal_editor.py` | Signal table model and delegate. Every edit goes through `make_constant`/`make_random`; a rejected cell blinks and the old value stays. |
| `widgets/range_slider.py` | Two-handle slider for the replay time window. |
| `widgets/frame_checklist.py` | Shared searchable checklist (All/None/Invert, counts, optional grouping by node). |
| `bus_log.py` | `BusLogStrip` (counters, history deque) and `BusLogWindow` (live table; formats rows only while open, filter proxy attached only while a filter is typed). |
| `widgets/state_delegate.py` | Paints warn/error cells in reverse video. The `::item` QSS rules make Qt ignore the model's BackgroundRole, so every table showing states must use it. |
| `theme.py` | Builds the whole QSS and `QPalette` from **one** phosphor colour. |
| `crt.py` | Scanline + vignette overlay, flattened into one pixmap per size so each repaint is a single blit. Transparent to input, toggled in Settings. Also added to the dialogs and the bus log window. |
| `snapshot.py` | Offscreen render of the window to a PNG for visual checks. |
| `settings_dialog.py` | Phosphor colour presets/picker, CRT toggle, nominal bitrate. |
| `resources/fonts/` | Bundled IBM Plex Mono (+ OFL licence). |

## The send pipeline

```
Schedule ──next()──▶ SendEngine (thread) ──send()──▶ Sink (SocketCAN)
                         │
                         └─ append TxRecord ─▶ deque ◀─ QTimer (~30 Hz) drains ─ GUI models
```

- **Schedule protocol:** `peek() -> Scheduled | None` (idempotent until `advance()`) and `advance()`. `Scheduled = (at, frame, index)`, where `at` is seconds on the schedule's own timeline and `None` means finished. A schedule never sleeps and never knows about wall time, which is why every schedule is unit-testable by calling `peek`/`advance`.
- **SendEngine** maps timeline → monotonic deadline: `deadline = anchor_mono + (at - anchor_at) / speed`. Every run anchors on its first frame, so that frame goes out immediately.
  - It waits via `Clock.wait_until(deadline, cancel)` (real clock: sleep to −1 ms, then spin), sends, increments `late` when it is more than 1 ms past the deadline (a late frame is still sent), then calls `advance()`.
  - A frame is advanced only after it is sent. So `stop()` during a wait leaves the schedule positioned on the unsent frame.
- **Pause is not an engine feature.** REPLAY's Pause is `engine.stop()` with the schedule kept; Play calls `engine.start(schedule)` again; Stop also calls `schedule.seek(0)`. Seeking therefore only ever touches a schedule that no thread is running.
- **Clock protocol:** `now()`, `wait_until()`. The tests use a fake clock.
- **Sink protocol:** `send(OutFrame)`; raises `SendError`, which the engine counts and logs, and it keeps going.

### Threading invariants
- Exactly one engine thread sends frames. The GUI thread never touches the sink.
- **Engine → GUI:** the engine appends `TxRecord`s to a bounded `collections.deque` and updates plain counters. The GUI drains it on a QTimer. One Qt signal per frame is never emitted: at kHz rates that would starve the event loop.
- **GUI → engine (live edits):** configuration objects are **immutable**. The GUI publishes a change by swapping a whole reference (e.g. replacing a frame's `tuple[ValueSource, ...]` or its period). The engine reads that reference once per send. Swapping a reference is atomic, so no locks are needed on the send path. Mutating a config object in place breaks this.
- Structural changes (selection, order, mode, interface) are rejected by the GUI while running; see SPEC *Live edits*.
- `MainWindow._halt()` only consumes the remaining records. It must not run the end-of-run checks in `_drain()`, which call `_halt()` again; doing so caused infinite recursion once.

### GUI cost is timing cost
The GUI and the send thread share one GIL. Python code running on the GUI thread (model `data()`, label updates, `paintEvent`) delays the send thread's wake-ups. Measured 2026-11-01 (10× replay of the sample recording):
- The live-following instance table plus a 30 Hz refresh kept the GUI 97 % busy, with 100 ms stalls.
- With table following removed, a 10 Hz refresh (`DRAIN_MS`), the bus log drawn only while open and a flattened CRT layer, the GUI is 17 % busy with 13 ms stalls (41 % with the log window open).

Rules: add nothing that runs per frame on the GUI thread, keep refreshes at ≤10 Hz, and measure any new live widget against this baseline.

### Generator bursts
With all frames starting at t=0, ~80 frames sharing the 100 ms cycle fell due at once, and 75 % of sends were "late" just from queueing behind each other. This happened even with no GUI. PERIODIC therefore spreads phases by default (`GeneratorConfig.phase`), and `_RenderingSchedule` reuses the encoded frame while a plan's sources are all Constant (cache keyed on plan identity, so live edits invalidate it). After both changes: 43 late in 6 600 sends, p50 lateness 0.001 ms.

### Timing reality
Measured on a desktop kernel with vcan (20 s of the sample recording at 1×, visible window): inter-frame error p50 ≈ 0.05–0.06 ms, p99 ≈ 0.8–1.6 ms (noisy). The remaining tail is GIL contention plus OS scheduling. A shorter GIL switch interval and a longer spin window did not help. Removing it would need the sender in a separate process, real-time scheduling (`chrt`) or the kernel's broadcast manager.

## Data shapes worth knowing
- In a recording, instance timestamps are kept as integer nanoseconds since the epoch, plus the file's UTC offset for display. The CSV carries 7 fractional digits (100 ns), so float seconds would lose ordering ties.
- Replay instances are pre-encoded at load (`bytes` per instance), so playback does no DBC work on the hot path.
- GENERATOR encodes at send time, because Random values change on every send.

## Theme rules
- Every colour comes from `theme.py`'s shade function over the phosphor colour plus the fixed background. Widgets don't hardcode colours.
- Warning and error states are dynamic properties (`state="warn"|"error"`) styled in the generated QSS (reverse video, markers). This keeps warnings and errors expressible without a second colour.
