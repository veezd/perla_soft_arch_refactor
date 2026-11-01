# canbus-mock — specification

The behavioural source of truth. When code and this file disagree, one of them is a bug: fix the code, or update this file in the same change if the behaviour is meant to change.

canbus-mock is a developer tool for the EV software stack. It transmits raw CAN frames on a Linux SocketCAN interface (`vcan*` or `can*`) so services such as `services/can-bridge` can be exercised without the car. It has two **modes**, REPLAY and GENERATOR, sharing one window, one interface, one DBC and one bus log.

## Shared behaviour

### DBC
- On start, the app locates the repo root and loads `can-db/CAN_DB.dbc`. Both modes use it: REPLAY to encode recorded values, GENERATOR to build frames.
- The loaded path is shown. "Open other DBC…" loads a different file; "Reload" re-reads the current one (e.g. after the DBC changed in git). Both are only available while stopped.
- Known DBC facts that the code must handle: extended (29-bit) IDs, DLC-0 frames, frames with no `GenMsgCycleTime`, signals with no min/max, enum (`VAL_`) signals. There is no multiplexing and no CAN-FD.

### Interface
- A dropdown lists the `can*` and `vcan*` interfaces found in `/sys/class/net`, with a refresh button, free-text entry and an up/down status indicator.
- The app never runs privileged commands. `scripts/setup-vcan.sh` (run with sudo) creates and raises `vcan0`; the UI hints at it when no interface is found.
- The interface can only be changed while stopped. A send error (interface down, TX buffer full) is counted and shown in the bus log, and the app keeps running. An unexpected error inside the send thread ends the run and is shown as `ERR sending stopped: …`.

### Mode switching
REPLAY ⇄ GENERATOR switching is allowed only while stopped. Each mode keeps its own state across switches.

### Run state
`STOPPED → RUNNING ⇄ PAUSED → STOPPED`. Pause exists in REPLAY. GENERATOR has Start/Stop.

### Bus log (shared)
- **Strip:** a thin strip above the status bar, in both modes. It shows live counters (frames/s, total sent, **late sends** (sent more than 1 ms after their deadline), send errors), the last frame sent, and an OPEN LOG button.
- **Window:** OPEN LOG shows a separate, non-modal, live window: a candump-style list of recently transmitted frames, newest last (time, ID (hex, extended marked), frame name, DLC, data hex, decoded signals, flag). It has FREEZE (stops updating the view; sending continues), CLEAR and a text filter. Its size, position and open/closed state persist.
- **History:** the last 5 000 frames are always kept. Rows are only formatted and drawn while the window is open, so a closed log costs nothing.

### Bus load
- Estimated load = Σ(frame bit length incl. worst-case bit stuffing × frames/s) / nominal bitrate. The nominal bitrate is a setting, default 500 kbit/s.
- ≥ 70 % shows a warning, > 100 % shows an error ("not achievable on a real bus"). Shown in both modes. In GENERATOR it is computed from the configuration before starting and measured live while running.

### Timing
- Sends are scheduled against absolute monotonic deadlines, so errors don't accumulate.
- Hybrid wait: sleep until ~1 ms before the deadline, then spin. The target jitter is < 0.5 ms.
- A late send is still sent (never dropped) and counted.

### Persistence
- The last session is restored automatically: window geometry and docks, interface, mode, DBC path, last replay file, replay filters, bitrate, theme.
- A GENERATOR **profile** is a JSON file holding the selected frames and their order, scheduling mode and parameters, per-frame periods, and per-signal value sources. Save/Load profile actions in GENERATOR. Profiles are meant to be shared and may be committed.

## REPLAY mode

### Input
- CSV or Parquet with the columns `timestamp, frame_name, sig_name, sig_val, unit`.
- `timestamp` is ISO-8601 with a UTC offset and up to 7 fractional digits (e.g. `2026-08-19T18:58:43.0668344+02:00`). Parquet may store it as a string or as a datetime.
- Rows are **not** guaranteed to be in time order.

### Building frame instances
1. Rows with equal `(timestamp, frame_name)` form one **frame instance** (one CAN frame on the wire).
2. Instances are sorted by timestamp (stable).
3. A signal missing from an instance takes the **last value seen** for that frame earlier in time order. If none has been seen yet, it takes the DBC initial value, or 0 if the DBC has none.
4. Each instance is encoded with the DBC at load time, so a bad row is caught before running.

### Bad input → Load report
- These are **skipped** and listed in a Load report (row number, frame, signal, reason, with totals per reason): unknown frame, unknown signal, unparsable timestamp/value, and values outside the signal's allowed range (see *Allowed range* below). An instance containing a bad row is skipped as a whole.
- A `unit` that differs from the DBC unit is an INFO entry. The value is still used as a physical value in the DBC's unit.
- The file always loads if at least one instance is valid.

### Playback
- Consecutive instances are sent with exactly the gap between their recorded timestamps, divided by the **speed** (0.25×–10×, default 1×).
- **Play / Pause / Stop.** Pause keeps the position. Stop returns to the first instance of the filtered set.
- **Position view:**
  - A progress/seek bar labelled `instance N / total` plus the recording timestamp. It can be dragged while paused or stopped.
  - While RUNNING, only the readout, the timestamp line and the seek bar update (10×/s). The instance table (time, ID, frame, decoded signals, data hex) stays still, because following it live delayed frames. On PAUSE, STOP or finish it jumps to and highlights the current instance. Double-clicking a row seeks to it while paused or stopped.
  - Speed, Cycle and loop gap sit beside the seek bar.
- **Cycle** toggle:
  - Off: playback ends after the last instance (state → STOPPED, position at end).
  - On: after the last instance, wait the **loop gap** (default 0 ms, configurable) and continue from the first instance.
  - A loop counter is shown.

### Filters (editable only while stopped)
- **Time window:** From/To fields `HH:MM:SS.mmm` in the recording's own local time (the offset stored in the file), prefilled with the file's first/last timestamps and kept in sync with a two-handle range slider. A date is shown when the recording spans more than one day.
- **Frames:** the panel shows one summary line ("All 22 frames" / "3 of 22 selected"; warning state when none are selected) and a SELECT… button. That opens a dialog styled like the Load report, with the frame checklist (search, ALL / NONE / INVERT, ID, instance counts). OK applies, CANCEL discards.
- The progress total reflects the filtered set immediately.

## GENERATOR mode

### Frame selection
The frame checklist lists every DBC frame grouped by sending node. Selected frames form an ordered list (in the order they were ticked). In SEQUENTIAL it can be reordered with UP/DOWN or Ctrl+↑/↓. A SENT column counts the frames sent in the current run.

### Scheduling modes (one active at a time)
- **PERIODIC:** every selected frame is sent on its own period. Periods are editable only in this mode.
  - **Phase SPREAD (default):** frames sharing a period start evenly spaced across it (e.g. 80 frames at 100 ms → one every 1.25 ms), like independent ECUs. **ALIGNED:** every frame starts at t=0, so frames sharing a period go out as one back-to-back burst; this is a stress test, and most of a burst will count as late.
  - The default period is the DBC `GenMsgCycleTime`. Frames without one default to 1000 ms and are marked "no DBC cycle".
  - A period shorter than the DBC cycle time is allowed but marked with a warning ("faster than defined on bus").
- **SEQUENTIAL:** the selected frames are sent in list order, one every **global gap** (ms). **Repeat** on: restart the list. Off: stop after one pass.
- **RANDOM:** each tick sends a uniformly random frame from the selection, one every **global gap**. **Repeat** on: run until stopped. Off: stop after **N** frames.

### Signal value sources
Every signal has exactly one source:
- **Constant:** a fixed physical value. Enum signals offer a dropdown of their named values. 1-bit signals offer a 0/1 toggle.
- **Random:** a fresh value for every send, drawn uniformly from the user's `[min, max]` and quantised to the signal's resolution. For enum signals, a uniform pick among the named values.

The default source is Constant, set to the DBC initial value, or 0 clamped into the allowed range.

### Allowed range and validation
- **Allowed range** of a signal: the DBC `[min, max]` when the DBC defines one. Otherwise, the range its raw bits can represent after scale/offset (respecting signedness).
- A value that can't be parsed or lies outside the allowed range is **rejected**:
  - the field shows the error state with the reason in a tooltip and the status bar;
  - the previous value is kept;
  - the app keeps running.
- A Random `[min, max]` must satisfy `allowed.min ≤ min ≤ max ≤ allowed.max`.
- A value between resolution steps is **rounded** to the nearest step, and the field then shows the rounded value.
- The same validation backs REPLAY's out-of-range check and profile loading. An invalid entry in a profile is rejected individually and reported; valid entries still load.

### Live edits
- **While running:** signal sources (Constant/Random switch, values, min/max) and PERIODIC periods take effect on the next send of that frame.
- **Needs Stop:** frame selection, frame order, scheduling mode, global gap, Repeat/N, interface, DBC, mode switch.

## Look and feel

A retro terminal look, strictly **monochrome**:
- **Palette:**
  - The background is near-black (`#0a0a0a`).
  - All UI is drawn in one **phosphor colour** and darker/dimmer shades of it.
  - The default phosphor colour is a toned-down off-white (`#d6d3c4`). It can be changed in Settings, with presets for off-white, P1 green and P3 amber plus a custom colour picker. It persists.
- **Font:** IBM Plex Mono (bundled, OFL) everywhere. Section headers are uppercase and bracketed: `[ REPLAY ]`.
- **Lines and inputs:** thin 1-px borders, a block cursor in inputs.
- **Status without colour:**
  - normal → plain;
  - warning → `[!]` marker + dim reverse video;
  - error → `[X]` marker + full reverse video and a short blink.
  - Status-bar messages are prefixed `WARN` / `ERR`.
- **CRT effect:** a subtle text glow and scanline overlay, on by default, toggled in Settings. It must never block input or cost noticeable frame time.
- The UI is compact and data-dense, and every table is keyboard-navigable.

## Out of scope
- Receiving and decoding foreign traffic (use `candump`, or `services/can-bridge`).
- Configuring interfaces or bitrates (needs root: `ip link`, `scripts/setup-vcan.sh`).
- CAN-FD and multiplexed signals (not present in the DBC).
