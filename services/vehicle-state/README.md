# vehicle-state

Computes the values the driver cares about (speed, odometer, battery, energy window,
active faults, vehicle status, display state) from the CAN frames of `can-bridge` and
streams them over gRPC. One process, one event-loop goroutine, one pure core per
domain ([ADR 0003](../../docs/adr/0003-consolidated-vehicle-state.md),
`docs/architecture.md` §6). Contract: `proto/perla/state/v1/state.proto`.

The shell (plan task 11: event loop, cache/stream server, core contract) is in `shell/` and
`core/core.go`; the domain cores (tasks 12–18) are one package each under `core/` and are
registered in `cores.go`. Their sections below follow the order of the event loop.

## Layout

```
main.go          flags -> wiring, exit codes (2 = invalid config, 1 = runtime error)
cores.go         the single registration point of the cores (fixed order)
core/core.go     Output, FrameCore, TickCore, derived-input consumers, Shutdowner, StatsSource, StatusSource, Env
core/<pkg>/      the pure cores: speed, battery, odometer, energy, faults, vehiclestatus, display
odometer_*.go    odometer shell: factory + core wrapper, state file store, admin modes (file I/O stays out of core/)
faults_factory.go faults flags and the optional errors.csv loader (file I/O stays out of core/)
shell/config.go  base flags + validation, CoreFactory/CoreBuilder (a core's flags and constructor)
shell/inputs.go  bounded frame queue, frame-name -> ID resolution, HealthService.Watch client
shell/loop.go    the event loop, header stamping, Env
shell/dispatch.go derived-input dispatcher (type switch on StateUpdate.Value)
shell/server.go  VehicleStateService.Subscribe on a perlakit/grpcserve Broker
shell/stats.go   core StatsSource counters -> perlakit/status counters
shell/service.go wiring of inputs, loop, server, status and systemd notify
```

## Event loop

One goroutine selects over: the frame queue, the health queue, a 25 ms ticker and the
context. Per event it calls the cores in the **fixed order** speed, battery, odometer,
energy, faults, vehiclestatus, display and publishes their outputs.

- **Frames:** a core gets a frame when the frame's ID is one of the names returned by its
  `Frames()`. A core that also implements the marker `FaultFrameCore` additionally gets
  every frame whose name ends with one of the `-faults-suffixes`.
- **Ticks** (`TickCore.OnTick`) and **health** (`HealthConsumer.OnHealth`, every
  `SystemHealth` from `HealthService.Watch`) reach the cores that implement them.
- **Derived inputs:** every `Output` produced in an event is passed to every *later* core
  that implements the matching typed consumer (`OnSpeed`, `OnOdometer`, `OnBattery`,
  `OnEnergy`, `OnFaults`, `OnVehicleStatus`); the outputs of those calls go further down
  the order the same way. A core never receives outputs of a later core.
- **Header:** set in one place, right before publishing: `service="vehicle-state"`,
  `seq` per kind from 1, `published_unix_ns`/`published_mono_ns`. Cores fill `source_*` only.
  An output with no value (core bug) is dropped and counted in `bad_outputs`.
- **Shutdown:** on SIGTERM/SIGINT the loop returns and calls every core's `Shutdown()`
  (registration order) before the process exits (the odometer flushes its unpersisted distance there).
  `TimeoutStopSec=10`.
- **Env** (`core.Env`, passed to every core constructor): `LastFrameMono()` is the
  `received_mono_ns` of the newest CAN frame processed (0 = none; never goes backwards),
  for the display's `data_link_ok` fallback; `FaultSuffixes()`; `StateDir()`.

Adding a core (tasks 12–18): implement the interfaces from `core/core.go`, expose a
`shell.CoreFactory` (registers its flags, returns its `CoreBuilder`) and add one line to
`coreFactories` in `cores.go`, at the right place in the fixed order.

## Inputs

- **can-bridge:** one `perlakit/bridgeclient` subscription with the union of the cores'
  frame names (resolved by `candb.IDByName`) and the IDs of every frame ending with a
  fault suffix (`candb.IDsWithSuffix`). An unknown frame name is a configuration error:
  the process prints all unknown names and exits with code 2. With no IDs at all the
  service sends `remove{}` instead of `add{}` (an empty `add` would mean *every* frame).
  Frames go into a bounded queue (4096); when it is full the **oldest** frame is dropped
  and counted in `dropped_frames`.
- **health-monitor:** `HealthService.Watch` client, reconnects forever (backoff 0.5 s to
  10 s, reset after a 30 s healthy stream). An unreachable health-monitor never affects
  the service.

## Server (`state.v1.VehicleStateService`, default `localhost:50052`)

`Subscribe(kinds[])` (empty = all kinds) first sends the latest cached value of every
requested state kind, then live updates. Every kind except `FAULT_EVENT` is cached;
`FAULT_EVENT` is an event stream. Per-subscriber buffer of 256: when it is full, state
kinds coalesce (latest wins per kind) and events are dropped and counted
(`dropped_events`). `KIND_UNSPECIFIED` or an unknown kind is `InvalidArgument`.

## Status (`perlakit/status`, reported to health-monitor)

| State | Condition |
|-------|-----------|
| `OK` | bridge stream connected and a frame arrived within the last 2 s (with no subscribed IDs: bridge connected) |
| `DEGRADED` | `can-bridge disconnected`, or `no CAN frames in the last 2 s` (also the state until the first connection); or a core reports `DEGRADED` (odometer: `persist failed`) |
| `FAILED` | the service stopped with an error (e.g. listen address in use); or a core reports `FAILED` (odometer: `no odometer state, import required`, `odometer state corrupted`, `odometer state unreadable`) |

A core can also report its own health by implementing `core.StatusSource` (`Status() (state, reason)`,
safe for concurrent use): at every status evaluation the shell asks all such cores and the **worst
state wins** (`OK` < `DEGRADED` < `FAILED`); the reasons of every unhealthy source are joined with `; `.
The odometer uses it (`DEGRADED` `persist failed`).

Shell counters: `frames_in`, `dropped_frames`, `outputs`, `bad_outputs`, `dropped_events`,
`health_in`. Gauge: `subscribers`.

Core counters: a core that implements `core.StatsSource` (`Stats() map[string]uint64`,
cumulative values, snake_case keys) is read at startup and then about once per second from
the event loop tick. Every key is published as the counter `<core.Name()>_<key>`. Because
`status.Counter` only has `Add`, the shell keeps the last value per counter and adds the
delta; a value that decreases is never subtracted (the shell logs one warning per counter
and resyncs), and keys that first appear later get their counter then. Cores without
`StatsSource` publish nothing. Levels (e.g. the number of active faults) are not counters
and are not exposed. Counters per core:

| Core (`Name()`) | Counters |
|-----------------|----------|
| `speed` | `speed_frames_left`, `speed_frames_right`, `speed_published`, `speed_bad_frames` |
| `battery` | `battery_frames`, `battery_stale_jk_comm`, `battery_stale_voltage`, `battery_stale_missing`, `battery_stale_no_fresh`, `battery_bad_soc`, `battery_bad_soh`, `battery_old_frames` |
| `odometer` | `odometer_samples`, `odometer_gaps_skipped`, `odometer_persists`, `odometer_persist_errors` |
| `energy` | `energy_samples_accepted`, `energy_samples_rejected_stale`, `energy_samples_rejected_invalid`, `energy_samples_duplicate`, `energy_gaps` |
| `faults` | `faults_error_frames`, `faults_raised`, `faults_changed`, `faults_cleared`, `faults_bad_code`, `faults_evicted`, `faults_empty_frames` |
| `vehiclestatus` | `vehiclestatus_frames_control`, `vehiclestatus_frames_lights`, `vehiclestatus_unknown_value`, `vehiclestatus_missing_signal`, `vehiclestatus_old_frames` |
| `display` | `display_published`, `display_coalesced` |

systemd: `READY=1` once the gRPC listener is open (bridge and health-monitor may still be down),
`WATCHDOG=1` while the event loop iterates.

## Base flags (cores add theirs)

| Flag | Default | Meaning |
|------|---------|---------|
| `-addr` | `localhost:50052` | gRPC listen address |
| `-bridge-addr` | `localhost:50051` | can-bridge |
| `-health-addr` | `localhost:50053` | health-monitor (status reports and `Watch`) |
| `-state-dir` | `/var/lib/perla/state` | persistent state (odometer) |
| `-faults-suffixes` | `_NODE,_EMCY` | name suffixes of fault frames, subscribed besides the cores' frames; may be empty |
| `-log-level` | `info` | `debug`, `info`, `warn`, `error` |

Invalid values exit with code 2 and a message. Deployed through `perla.yaml`
`services.vehicle-state.*` (`-addr` from `endpoints.vehicle-state`, `-bridge-addr` and
`-health-addr` from `endpoints.can-bridge`/`endpoints.health-monitor`, `-state-dir` from
`paths.state_dir`, `-log-level` from `log_level`, else `defaults.log_level`; [ADR 0009](../../docs/adr/0009-shared-config-sections.md)) and `vehicle-state.service` (`Type=notify`, `WatchdogSec=5`,
`StateDirectory=perla perla/state`, `Nice=-5`, `TimeoutStopSec=10`);
`scripts/services.sh install vehicle-state`.

## Core: speed (`core/speed`, plan task 12)

Vehicle speed from both motor RPMs. Implements `FrameCore` + `TickCore`, provides
`vehicle.v1.Speed` (kind `SPEED`; consumed later by the odometer and the display).
Inputs: `EngineLeft_STATIC_TPDO1.LeftMotorRPM` and `EngineRight_STATIC_TPDO1.RightMotorRPM`
(names are flags). Math from `rpi_utilities/speed.py`.

- **Per-motor freshness:** each motor keeps its last RPM and `received_mono_ns`. A motor is
  *fresh* while `now - received_mono_ns <= motor-stale-after`. Frames replayed from the
  can-bridge snapshot after a (re)connect follow the same rule, so an old cached frame is
  simply not fresh. An older frame never overwrites a newer one.
- **Value:** both fresh: `(|L| + |R|) / 2 * kmh-per-rpm`, `source=BOTH`. One fresh:
  `|X| * kmh-per-rpm`, `LEFT_ONLY` / `RIGHT_ONLY`. None fresh: `valid=false`, `source=NONE`,
  `speed_kmh` = the last valid value (informational only). RPM arrives signed, hence the
  absolute values. `left_rpm` / `right_rpm` carry the raw signed value whenever known
  (also when stale), for diagnostics.
- **Header:** `source_mono_ns` / `source_unix_ns` = the newest *used* motor frame
  (`received_mono_ns` / `Frame.timestamp`); with no fresh motor, the newest known frame.
- **Publishing:** the first output right after the first accepted motor frame; then after
  every accepted frame but not more often than `speed-min-publish-interval`. A change of
  `valid` or of `source` is published immediately. A frame held back by the rate limit is
  published by the next tick or frame once the interval has elapsed, so the last value of a
  burst is never lost. On tick: when both motors went stale, `valid=false` is published
  once (also a single motor going stale changes `source` and is published at once). A
  heartbeat goes out every 1 s when nothing else was published. Before the first motor
  frame nothing is published.
- **Bad frames:** a motor frame without its signal, or with NaN/Inf, is ignored (the previous
  value stays) and counted in `bad_frames`.

| Flag | Default | Meaning |
|------|---------|---------|
| `-speed-left-frame` / `-speed-left-signal` | `EngineLeft_STATIC_TPDO1` / `LeftMotorRPM` | left motor RPM |
| `-speed-right-frame` / `-speed-right-signal` | `EngineRight_STATIC_TPDO1` / `RightMotorRPM` | right motor RPM |
| `-kmh-per-rpm` | `0.02199` | `2*pi*wheel_radius*60/(1000*gear_ratio)` for 0.35 m and 6:1 |
| `-motor-stale-after` | `300ms` | a motor with no frame for longer is not used |
| `-speed-min-publish-interval` | `50ms` | rate limit of the output (max 20 Hz) |

Config keys in `perla.yaml`: `speed_left_frame`, `speed_left_signal`, `speed_right_frame`,
`speed_right_signal`, `kmh_per_rpm`, `motor_stale_after`, `speed_min_publish_interval`.
Invalid values (empty names, non-positive `kmh-per-rpm` or `motor-stale-after`, negative
interval, a signal the DBC frame does not have) and an unknown frame name exit with code 2.

Counters (`Core.Stats()`, reported as `speed_<key>`): `frames_left`, `frames_right` (accepted frames), `published`,
`bad_frames`.

Failure behaviour: one motor silent: speed from the other (`LEFT_ONLY` / `RIGHT_ONLY`);
both silent for more than `motor-stale-after`: `valid=false` (consumers must not use
`speed_kmh`); can-bridge down: same as both silent, the cached last value is never presented
as current because it ages out.

## Core: battery (`core/battery`, plan task 14)

Turns `BMSMaster_JK_Pack` (ID 140, 1000 ms) into a verified `battery.v1.BatteryPack`
(`KIND_BATTERY`). It is the only place that knows the JK rules. All signals arrive in one
frame, so they describe one measurement instant and nothing is buffered across frames.

Per frame, the first matching rule wins:

| Condition | Output |
|-----------|--------|
| `PackVoltage`, `PackCurrent` or `StatusFlags` missing | `stale=true`, `SIGNAL_MISSING` |
| `StatusFlags & (1 << jk-comm-error-bit)` | `stale=true`, `JK_COMM_ERROR` |
| `PackVoltage <= 0` | `stale=true`, `INVALID_VOLTAGE` |
| otherwise | `stale=false`: `current_a = sign * PackCurrent`, `power_kw = voltage_v * current_a / 1000` |

- **Stale values:** for every `stale=true` output the value fields (`voltage_v`, `current_a`,
  `power_kw`, `soc_pct`, `soh_pct`) keep the **last good reading** (zero before the first one).
  When the JK link is down the BMS freezes the values, so zeroing them would look like an
  empty battery. `status_flags` always carries the raw flags of the frame (0 if the signal is
  missing); `header.source_*` come from the frame.
- **Power:** positive = draw, negative = charging, regen or MPPT surplus (negative power
  while parked in the sun is a correct reading).
- **SOC / SOH:** `soc_pct` and `soh_pct` are set only when the signal is present and in
  0..100; otherwise they are unset and `bad_soc` / `bad_soh` is incremented.
- **Silence:** the core ticks every 500 ms (measured from `nowMono`, the shell ticks every
  25 ms). No frame for `-battery-stale-after` publishes **once** `stale=true`,
  `NO_FRESH_FRAME` with the last known values; the next frame clears it. With no frame ever
  seen nothing is published.
- **Cached frame at startup:** a frame replayed from the can-bridge cache whose
  `received_mono_ns` is older than `-battery-stale-after` is published with its own values
  and `NO_FRESH_FRAME`. A frame not newer than the latest accepted one (e.g. a snapshot
  replay after a can-bridge reconnect) is ignored (`old_frames`).

Flags (`perla.yaml` `services.vehicle-state.battery_*`, snake_case):

| Flag | Default | Meaning |
|------|---------|---------|
| `-battery-frame` | `BMSMaster_JK_Pack` | DBC frame name |
| `-battery-signal-voltage` | `BMSMaster_JK_PackVoltage` | pack voltage [V] |
| `-battery-signal-current` | `BMSMaster_JK_PackCurrent` | pack current [A], JK's own sign |
| `-battery-signal-soc` | `BMSMaster_JK_SOC` | state of charge [%] |
| `-battery-signal-soh` | `BMSMaster_JK_SOH` | state of health [%] |
| `-battery-signal-status-flags` | `BMSMaster_JK_StatusFlags` | status bit mask |
| `-battery-current-sign` | `-1` | `current_a = sign * PackCurrent`; only `1` or `-1` |
| `-battery-jk-comm-error-bit` | `6` | StatusFlags bit = JK comm error (0..31) |
| `-battery-stale-after` | `3s` | no frame this long = `NO_FRESH_FRAME` |

Invalid values exit with code 2: sign other than ±1, bit outside 0..31, non-positive
duration, empty name, or a signal that is not in the frame in the DBC (an unknown frame name
is reported by the shell with the other unknown frames).

Counters (`Core.Stats()`, reported as `battery_<key>`): `frames`, `stale_jk_comm`, `stale_voltage`, `stale_missing`,
`stale_no_fresh`, `bad_soc`, `bad_soh`, `old_frames`.

### Sign of the current: verify on the car

The current DBC (CAN-DATABASE master, 2026-09-19) says `BMSMaster_JK_PackCurrent` is
**positive = charging, negative = discharging** (JK's own sign), so the default
`-battery-current-sign -1` makes `current_a` positive on discharge. `rpi_utilities/energy.py`
multiplies `V * I` as if positive meant discharge, so the two sources disagree. **Acceptance
needs a car check:** with the motors driving (discharging), `power_kw` must be positive. If it
is not, flip the default (`battery_current_sign` in `perla.yaml` and the flag default in
`core/battery/factory.go`) and record the finding here.

Result of the car check: _not done yet_.

## Core: odometer (`core/odometer` + `odometer_*.go`, plan task 13)

Integrates the speed from the speed core into a total distance and stores it safely. Never a
silent 0 km (P4): without a trustworthy file the odometer publishes `valid=false`.

**Split.** `core/odometer` is the pure core (`SpeedConsumer` + `TickCore`): trapezoid integration,
the decision *when* to write (`PersistRequested`, `FlushRequest`) and the published
`vehicle.v1.Odometer{total_km, persisted_km, valid}`. All file I/O is shell-side in package main:
`odometer_factory.go` (flags, `odometerCore` wrapper: `Shutdowner` + `core.StatusSource`),
`odometer_store.go` (format, load/validate, corrupt-rename, atomic write via
`perlakit/atomicfile`: tmp + fsync + rename + fsync dir) and `odometer_admin.go` (admin modes).

**Integration (per `Speed`, time = `header.source_mono_ns`, never the processing time):**
1. current or previous sample `valid=false` (or no previous one): remember the sample, no integration;
2. `dt <= 0` (duplicate / out of order): the sample is ignored, previous one kept, `gaps_skipped++`;
   `dt > max-integration-gap` (1 s): a gap, no distance added (P12), `gaps_skipped++`, integration
   resumes from this sample; `dt == max` is still integrated;
3. otherwise `total_km += (v_prev + v_cur) / 2 * dt / 3600 s` (trapezoid, as in `mileage.py`);
4. `total_km` never decreases (negative speed counts as `|v|`, NaN/Inf as an invalid sample).

**State file** `<state-dir>/odometer.json`: `{"format":1,"total_km":<float>,"written_unix_ns":<int>}`.
It replaces the dual-slot file of the old docs.

| When | What |
|------|------|
| write | `total_km - persisted_km >= persist-min-delta-km` (0.1), or something is unpersisted and `persist-max-interval` (60 s) passed since the last write (or start), or on SIGTERM (`Shutdown`, any amount) |
| write fails | the value stays in RAM, retry every 5 s, status `DEGRADED` `persist failed`, counter `persist_errors`; success clears it |
| load: valid | JSON, `format == 1`, `total_km` present, `0 <= total_km < max-plausible-km` (1e6): `valid=true` |
| load: file missing | `valid=false`, status `FAILED` `no odometer state, import required`; no file is created |
| load: corrupt / out of range | `valid=false`, status `FAILED` `odometer state corrupted`; the file is renamed to `odometer.json.corrupt-<unix>` (never overwritten silently) |
| load: unreadable (I/O, permissions) | `valid=false`, status `FAILED` `odometer state unreadable`; the file is left alone |

While `valid=false` the core still integrates from 0 (the energy core needs deltas) and publishes
`valid=false`, but **never writes the file** until an admin mode fixes it and the service restarts.

**Publishing:** `Odometer` every `odometer-publish-interval` (500 ms; the first one on the first tick) and
right after each write. `header.source_*` are those of the newest speed sample.

| Flag | Default | Meaning |
|------|---------|---------|
| `-odometer-persist-min-delta-km` | `0.1` | write when this many km are unpersisted |
| `-odometer-persist-max-interval` | `60s` | write at least this often while anything is unpersisted |
| `-odometer-max-integration-gap` | `1s` | longer gaps between samples are not integrated |
| `-odometer-max-plausible-km` | `1000000` | a stored value at or above this is corrupt |
| `-odometer-publish-interval` | `500ms` | publication period |

Config keys in `perla.yaml`: `odometer_persist_min_delta_km`, `odometer_persist_max_interval`,
`odometer_max_integration_gap`, `odometer_max_plausible_km`, `odometer_publish_interval`. Non-positive
values exit with code 2. Counters (`Core.Stats()`): `samples`, `gaps_skipped`, `persists`, `persist_errors`.

### Admin modes (run with the service stopped)

Flags of the same binary; the mode runs right after the flags are parsed and the process exits
(the service does not start). They use `-state-dir` (default `/var/lib/perla/state`) and
`-odometer-max-plausible-km` for the range check. Only one mode at a time. Run as the service
user so the file keeps its owner, e.g. `sudo -u perla perla-vehicle-state -state-dir ... --odometer-show`.

| Flag | Action | Exit code |
|------|--------|-----------|
| `--odometer-import-legacy <mileage.txt>` | parse the one float of the old `rpi_utilities` `mileage.txt` (e.g. `12345.6789`), check `0 <= km < max`, write the state file, print old/new | 0 ok; 2 empty / not a number / out of range (nothing written); 1 file unreadable or write failed |
| `--odometer-set-total-km <km>` | write the value (manual correction, e.g. after an SSD swap), print old/new | 0 ok; 2 not a number / out of range (nothing written); 1 I/O error |
| `--odometer-show` | print the file path, whether it is valid, `total_km`, the write time and the raw content; changes nothing | 0 |

A corrupt old file is moved to `odometer.json.corrupt-<unix>` before an import / set writes the new
one (the move is reported); an unreadable one makes the command fail instead of overwriting it.
Output goes to stdout (`state file:`, `old:`, `new:`), errors to stderr.

### Car migration note

Before the first start on the car: stop the old `rpi_utilities`, then run
`perla-vehicle-state --odometer-import-legacy /path/to/mileage.txt` (stop `perla-vehicle-state` first if it
is already running), check it with `--odometer-show`, then start the unit. Without the import the service
runs, but the odometer is `valid=false` and the status is `FAILED` `no odometer state, import required`
(the display shows no mileage instead of a wrong one).

## Core: energy (`core/energy`, plan task 15)

Average pack power [kW] and consumption [kWh/km] in a moving window (15 min), as
`battery.v1.EnergyWindow` (`KIND_ENERGY`). A port of `rpi_utilities/energy.py` (the Python is
authoritative for the maths), with three deliberate differences: values are **not rounded** (the
screen rounds), time comes from `header.source_mono_ns` of the battery sample instead of
`time.monotonic()` at processing, and nothing is buffered (the battery core delivers whole-frame
samples). Pure core, no ticks, no frames: it implements `OnBattery` and `OnOdometer`, and an
`EnergyWindow` exists only together with an accepted power sample.

**Inputs**

- `BatteryPack`: accepted only when `stale=false` and `source_mono_ns` is newer than the previous
  accepted sample. `P = power_kw * 1000` W, `t = source_mono_ns`. `stale=true` is counted in
  `samples_rejected_stale` (checked first: the battery core's `NO_FRESH_FRAME` output repeats the
  last good `source_mono_ns` and is not a duplicate); a sample not newer than the last accepted one is
  `samples_duplicate`; a NaN/Inf power is `samples_rejected_invalid` (it would poison the sums for good).
- `Odometer`: the latest `total_km` (used also when `valid=false`: only deltas matter). The delta of a
  sample is `max(0, km - km_at_previous_sample)`, so an odometer that goes down adds nothing, and the first
  `Odometer` seen after start is never a jump by the whole mileage (the delta is 0 until the previous sample
  also had an odometer value).

**Algorithm** (cumulative sums since start: energy `E` [J], covered time `C` [s], distance `D` [km], and a
history of `(t, E, C, D)`):

1. First sample: reference point, history `(t, 0, 0, 0)`, no output.
2. `dt = t - t_prev`. If `0 < dt <= max-gap`: `E += (P_prev + P) / 2 * dt` (trapezoid), `C += dt`,
   `D += delta_km`. Otherwise it is a **gap**: nothing is added (energy, time and distance are cut
   together, otherwise kWh/km would be understated), counter `gaps`.
3. Append `(t, E, C, D)`; drop the first entry while there are more than one and the second is at
   `t - interval` or older (the newest entry older than the window stays as its reference point).
4. Window start: linear interpolation of all three sums between the first two entries at `t - interval`
   (the first entry itself while the window is not full yet).
5. `dE, dC, dD` = now minus window start. `dC <= 0`: no output (also after a gap longer than the window,
   where Python would republish the old value).
6. `energy_kwh = dE / 3.6e6`; `avg_power_kw = dE / dC / 1000` (divided by the time **covered by data**, so a gap
   does not look like driving with zero draw); `consumption_kwh_per_km = energy_kwh / dD` only when
   `dD >= min-distance-km`; `distance_km = dD`; `interval_s` = the configured window length (constant);
   `coverage = min(1, dC / interval_s)`.
7. Published when at least `report-period` of **sample time** passed since the last publication (the first
   one on the first sample with `dC > 0`).

`header.source_*` are those of the last accepted battery sample, so with no fresh samples the last window
ages and the display marks it `STALE` after its 15 s. A restart zeroes the window (`coverage` then shows it
honestly). Power is net pack power: negative parked in the sun is a correct reading (negative `avg_power_kw`
and `energy_kwh`).

| Flag | Default | Meaning |
|------|---------|---------|
| `-energy-interval` | `900s` | window length |
| `-energy-report-period` | `5s` | publish at most this often (sample time) |
| `-energy-max-gap` | `5s` | a longer gap between samples is cut out |
| `-energy-min-distance-km` | `0.01` | consumption only at or above this window distance [km] |

Config keys in `perla.yaml`: `energy_interval`, `energy_report_period`, `energy_max_gap`,
`energy_min_distance_km`. Non-positive values exit with code 2. Counters (`Core.Stats()`, reported as
`energy_<key>`): `samples_accepted`, `samples_rejected_stale`, `samples_rejected_invalid`, `samples_duplicate`,
`gaps`. (`history_len` and `coverage` from the old docs are levels, not counters; `coverage` is in the message.)

## Core: faults (`core/faults` + `faults_factory.go`, plan task 16)

Tracks the faults that CAN nodes report in `*_NODE` / `*_EMCY` frames: raised, changed,
cleared (fixes P5: faults were never cleared and the screen hid them blindly after 60 s).
The shell delivers every frame whose name ends with one of `-faults-suffixes` through the
`FaultFrameCore` marker; the core has no frame list of its own.

**Decoding.** The code is the signal `Error_Code`, else the first signal (EMCY frames, e.g.
`LeftMotorErrorMsg`), else bytes 0-1 little-endian of `raw_data` (signal-less frames such as
`MPPT_NODE`; layout to confirm with electronics, switch `-faults-raw-fallback=false` to
disable). A code must be a non-negative integer, otherwise the frame is ignored
(`bad_code`). `severity` comes from `Severity`, `node_halted` from `Node_Execution_Halted`.
`node` is the frame name without the suffix (`EngineLeft_STATIC_EMCY` -> `EngineLeft_STATIC`).

**State machine (per frame name).** no fault + code != 0 -> `RAISED`; same code -> only
`last_seen`/`occurrences`; other code != 0 -> `CHANGED` (`previous_code`, `raised_unix_ns`
and `occurrences` restart); code 0 -> `CLEARED`; code 0 with no fault -> nothing. An
unreadable frame never clears a fault. `raised_unix_ns` is the timestamp of the raising frame.

**Outputs.** `ActiveFaults` (newest `raised_unix_ns` first) on every change of the set and
every 1 s (the first one on the first tick, so an empty list is published too); the 1 s
publication carries the up-to-date `last_seen`/`occurrences`. `FaultEvent` on
RAISED/CHANGED/CLEARED (not cached by the server). Header `source_*` is the frame that
caused the change.

**Startup grace.** Events produced during the first `-faults-startup-grace` after the core's
first call carry `restored=true` (cached frames that can-bridge sends on (re)subscribe). The
core cannot tell a cached frame from a live one, so a fault that really appears in the first
seconds is flagged restored too.

**Names.** `-faults-errors-csv` (the unit passes `@REPO@/can-db/errors.csv`, `@REPO@` being the
repository root rendered by `scripts/services.sh`) holds `frame_name,code,name` rows (code
decimal or `0x` hex; the first column is a frame name, looked up first, or a node name).
The file is read once at start. A missing file or an empty flag is **not** an error:
`name = ""`, `name_known = false`. A wrong header or an unreadable file exits with code 2;
unreadable rows are skipped with one warning.

**Limits.** `-faults-max-active` (64): beyond it the oldest fault is dropped from the list
without an event and counted in `evicted`.

**Optional, off by default.** `-faults-auto-clear` (`suffix=duration` list, e.g. `_NODE=10s`):
a fault whose frame is not re-confirmed for that long is cleared (only for nodes that send the
frame cyclically, never for event-driven `_EMCY`). `-faults-node-silence` (`frame=period`
list, e.g. `MPPT_NODE=1s`): no frame of that name for 3 periods (counted from start for a node
never heard) raises a `NODE_SILENT` fault "No communication" (code 0), cleared by the next
frame of that name; it lives next to a reported fault of the same frame.

| Flag | Default | Meaning |
|------|---------|---------|
| `-faults-errors-csv` | empty (unit: `@REPO@/can-db/errors.csv`) | fault code names |
| `-faults-raw-fallback` | `true` | code from `raw_data` bytes 0-1 for signal-less frames |
| `-faults-startup-grace` | `5s` | window with `restored=true` |
| `-faults-max-active` | `64` | active fault limit |
| `-faults-auto-clear` | empty (off) | `suffix=duration,...` |
| `-faults-node-silence` | empty (off) | `frame=period,...` |

Config keys in `perla.yaml`: `faults_suffixes` (the base `-faults-suffixes`), `faults_raw_fallback`,
`faults_startup_grace`, `faults_max_active`, `faults_auto_clear`, `faults_node_silence`;
`-faults-errors-csv` has no key (the unit always passes `@REPO@/can-db/errors.csv`).

Counters (`Core.Stats()`, reported as `faults_<key>`): `error_frames`, `raised`, `changed`, `cleared` (every CLEARED
event), `bad_code`, `evicted`, `empty_frames` (no code to read, or no frame name); the
number of active faults is a level and is not reported as a counter. Invalid flag values (non-positive limit, malformed list, unknown frame in
`-faults-node-silence`, auto-clear suffix that is not a fault suffix) exit with code 2.

## Core: vehicle status (`core/vehiclestatus`, plan task 17)

Turns the driver-control signals from numeric CAN values into `vehicle.v1.VehicleStatus`
(`KIND_VEHICLE_STATUS`): gear (P/R/N/D), headlights, turn signals and hazard. It only mirrors
the state; icon choice and light logic are not its job.

| Frame | Signal | VAL_ → enum | Cycle |
|-------|--------|-------------|-------|
| `Dashboard_Control` (993) | `PRND` | 0 P, 1 R, 2 N, 3 D | 100 ms |
| `Dashboard_Lights` (994) | `Headlights` | 0 OFF, 1 AUTO, 2 DAY, 3 NIGHT, 4 HIGH_BEAMS | event-driven |
| | `TurnSignal_Left` / `_Right` | 0 OFF, 1 ONCE, 2 ON | |
| | `Emergency` | 0 → `hazard=false`, 1 → `hazard=true` | |

- **Mapping:** by numeric value, from tables in `core/vehiclestatus/tables.go`. A value outside
  a table gives `GEAR_UNKNOWN` / `HEADLIGHTS_UNKNOWN` / `TURN_SIGNAL_UNKNOWN` and increments
  `unknown_value` (once per bad signal per accepted frame). `Emergency` is a `bool` in the proto,
  so an out-of-table value gives `hazard=false` and is counted. `Signal.label` from the bridge
  is not used.
- **Contract with the DBC:** `dbc_test.go` compares every code table with the `VAL_` table from
  `can-db/CAN_DB.dbc` (`candb.ValueTable`, names normalised: case and `_` ignored, so
  `HIGHBEAMS` = `HEADLIGHTS_HIGH_BEAMS`). A DBC change without a code change fails that test;
  a negative-control test proves the comparison detects added, removed, renamed and renumbered values.
- **Gear freshness (`gear_freshness`):** `FRESH` while the newest `Dashboard_Control` has
  `received_mono_ns` at most `-status-gear-stale-after` old, `STALE` after that (the last gear
  stays and the display dims it), `MISSING` before the first gear frame. The tick (25 ms from
  the shell) re-evaluates it, so a stale gear is published within one tick of the threshold.
  A cached frame from the bridge that is already older than the threshold is `STALE` at once.
- **Lights:** the lights frame is event-driven (`GenMsgCycleTime 0`), so its age means nothing
  and there is no freshness for it. `lights_known=false` (and the light fields unset) until the
  first `Dashboard_Lights` frame; a cached frame counts. Whether the CAN link is alive is added
  by the display core.
- **Publishing:** on any change of a field (including freshness) and at least every 1 s
  (heartbeat, measured from the last publication). The first tick publishes the initial state if
  nothing came out yet, so a silent bus shows as `gear_freshness=MISSING`, `lights_known=false`
  instead of no status. `header.source_*` come from the newest accepted frame of either kind.
- **Ignored frames:** a frame not newer than the last accepted one of its kind (a snapshot replay
  after a can-bridge reconnect, `old_frames`), and a frame without one of its signals
  (`missing_signal`; the lights frame is atomic, so a partial one is not mixed in).

Flags (`perla.yaml` `services.vehicle-state.status_*`, snake_case). The four lights signal
names (`Headlights`, `TurnSignal_Left`, `TurnSignal_Right`, `Emergency`) are fixed in the code:

| Flag | Default | Meaning |
|------|---------|---------|
| `-status-control-frame` | `Dashboard_Control` | DBC name of the gear frame |
| `-status-gear-signal` | `PRND` | gear signal |
| `-status-lights-frame` | `Dashboard_Lights` | DBC name of the lights frame |
| `-status-gear-stale-after` | `500ms` | gear frame older than this = `STALE` |

Invalid values exit with code 2: empty name, both frames the same, non-positive duration, or a
signal that is not in its frame in the DBC (an unknown frame name is reported by the shell with
the other unknown frames).

Counters (`Core.Stats()`): `frames_control`, `frames_lights`, `unknown_value`, `missing_signal`,
`old_frames`.

## Core: display (`core/display`, plan task 18)

Builds the one `display.v1.DisplayState` (`KIND_DISPLAY`) the driver screen draws and judges
how fresh each group is. It is registered **last**, so it receives the outputs of all the other
cores (`OnSpeed`, `OnVehicleStatus`, `OnBattery`, `OnEnergy`, `OnOdometer`, `OnFaults`), the
`SystemHealth` stream (`OnHealth`) and the 25 ms tick, and reads `Env.LastFrameMono()`. It
computes nothing in the domain and does not format numbers or pick icons.

**Freshness** (defaults; `STALE` keeps the last value, the screen dims it; `MISSING` carries
zero values):

| Group | `FRESH` when | `MISSING` when | else |
|-------|--------------|----------------|------|
| `speed` | `valid` and source age ≤ 500 ms | never received | `STALE` |
| `gear` (`gear_freshness`) | `VehicleStatus.gear_freshness == FRESH` | never received, or the status says `MISSING` | `STALE` |
| `lights` | `lights_known` and `data_link_ok` | never received, or `!lights_known` | `STALE` |
| `battery` | `!stale` and source age ≤ 3 s | never received | `STALE` |
| `energy` | source age ≤ 15 s | never received | `STALE` |
| `odometer` | `valid` and published age ≤ 3 s | never received, or `!valid` | `STALE` |
| `system` | `SystemHealth` received ≤ 3 s ago | never received | `STALE` |

*Source age* is `now - header.source_mono_ns` of the message (its receipt time if the producing
core left it 0). *Published age* of the odometer is `now - header.published_mono_ns`; the loop
stamps it right before handing the message on, so it is practically the receipt time.
Freshness is re-evaluated on every tick, so a group that just ran out of time turns `STALE`
within one tick (25 ms) of the threshold. Cores share one process and one goroutine (ADR 0003),
so the old "producer OFFLINE" and "retained message older than 3 heartbeats" rules have nothing
to detect and are not implemented.

**`system.data_link_ok`** (only the lights depend on it):

- It needs a CAN frame processed by vehicle-state in the last **1 s** (`Env.LastFrameMono()`;
  `now - LastFrameMono < 1 s`, `LastFrameMono == 0` = no frame yet).
- While the `SystemHealth` is usable (received ≤ `-display-stale-after-system` ago), `can-bridge`
  must also be in that `SystemHealth` with state `OK` and `last_seen_age_ms ≤ 2000`.
  `health.v1.ServiceSummary` has no `last_frame_age_ms` (can-bridge reports it only as a gauge
  to health-monitor, which turns > 2 s into a "no CAN data" warning), so "frames flow" comes
  from the loop's own clock and "can-bridge is healthy" from its reported state (`OK` there
  means a frame within the last 3 s, `DEGRADED` after that). The two are combined with AND.
- **Fallback:** with health-monitor never connected or its `SystemHealth` stale, only the frame
  rule applies, so the lights do not go `STALE` just because monitoring is down (`system` is
  `MISSING`/`STALE` then, the screen shows its "no supervision" sign).

**Other fields.** `faults.top` = the first `-display-max-faults` of `ActiveFaults` (already
newest first, task 16), `faults.total_active` = its length, `faults.max_faults_shown` = the flag.
`system.overall` = `SystemHealth.overall`; `system.warnings` = the texts of up to
`-display-max-warnings` warnings, `severity_level` descending (FAILED, DEGRADED, INFO) and the
health-monitor order within a level; warnings with an empty text (metric-only) are skipped.
`header.source_*` = the newest `source_mono_ns` (with its `source_unix_ns`) among the `FRESH`
groups that have a CAN source (so not the odometer and not `system`): the end-to-end latency.

**Publishing.** Any input, or a freshness/`data_link_ok` change caused by time passing (found on
the tick), marks the state dirty. A dirty state is published at once when ≥ `-display-min-interval`
(33 ms) passed since the last publication; otherwise it waits and goes out on the first tick
after the interval. When `-display-max-interval` (500 ms) passed with no publication a heartbeat
is published anyway. The first publication is immediate (first input or first tick), so a silent
system shows as all-`MISSING` rather than as no display state. 100 changes within 30 ms give
one publication, and one more ≥ 33 ms later.

Flags (`perla.yaml` `services.vehicle-state.display_*`, snake_case):

| Flag | Default | Meaning |
|------|---------|---------|
| `-display-min-interval` | `33ms` | minimum interval between publications (~30 Hz) |
| `-display-max-interval` | `500ms` | heartbeat: maximum interval between publications |
| `-display-stale-after-speed` | `500ms` | speed source older than this = `STALE` |
| `-display-stale-after-battery` | `3s` | battery source older than this = `STALE` |
| `-display-stale-after-energy` | `15s` | energy window source older than this = `STALE` |
| `-display-stale-after-odometer` | `3s` | odometer published longer ago than this = `STALE` |
| `-display-stale-after-system` | `3s` | `SystemHealth` received longer ago than this = `STALE` |
| `-display-max-faults` | `4` | faults in `faults.top` |
| `-display-max-warnings` | `3` | warnings in `system.warnings` |

Invalid values exit with code 2: a non-positive duration or number, or
`-display-max-interval` shorter than `-display-min-interval`.

Counters (`Core.Stats()`): `published` (display states sent), `coalesced` (input changes that
could not go out at once because of the minimum interval and were merged into a later
publication).

## Failure modes

| Failure | Behaviour |
|---------|-----------|
| can-bridge down or restarting | reconnects with backoff, `DEGRADED`; cached state stays served and ages (consumers judge freshness) |
| health-monitor down | `Watch` reconnects; status reports keep retrying; no effect on the loop |
| Slow gRPC client | its own buffer coalesces/drops, never blocks the loop |
| Frame burst | oldest frames dropped (`dropped_frames`) |
| Odometer file missing / corrupt / unreadable | `valid=false`, status `FAILED` (see the odometer core); the rest keeps running |
| Odometer write fails | value kept in RAM, retried every 5 s, status `DEGRADED` `persist failed` |
| Panic in a core | the process dies, systemd restarts it in ~1 s (shared fate, ADR 0003) |
