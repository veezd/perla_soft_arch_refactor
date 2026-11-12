# Perla RPi software architecture (current)

> Status: **accepted**, 2026-11-04. Replaces the design in
> `/home/igor/ekoenergia/perla_refactor_docs/docs/` (2026-09-27), which is kept as a
> historical archive. Where this document says "old docs §X", it points there; the
> old docs remain the authority **only** for the domain rules explicitly referenced
> (speed, odometer, battery JK, energy window, faults, vehicle status, display
> freshness). Everything about transport, deployment, logging and service split is
> superseded by this document and by `docs/adr/`.

Audience: engineers and coding agents implementing `docs/plan/`. Read this first,
then `docs/adr/`, then the task file you are assigned.

## 1. Context

Perla (Eko-Energia AGH) carries a Raspberry Pi 4B with an MCP2515 CAN module, an RTC
and an SSD over USB 3.0. Power is cut hard every time the car is switched off. The
Pi reads the vehicle CAN bus (`can0`, 500 kbit/s, ~100 messages / ~270 signals in
`CAN_DB.dbc`, on the order of 1000 frames/s), logs it, forwards it to the pitstop
and computes driver-facing values (speed, odometer, battery, energy, faults, lights).

The previous stack (Rust `dbc-can-bridge` over WebSocket, Python `rpi_utilities`
and `rpi_can_logger`, Qt `dashboard_driver_display`) is being replaced. The problem
list in old docs `01-stan-obecny-i-wymagania.md` §2 (P1–P13) is still the motivation.

## 2. Constraints (non-negotiable)

| ID | Constraint |
|---|---|
| C1 | Hardware: RPi 4B, SSD over USB, RTC, MCP2515 on `can0`. No GPS |
| C2 | Hard power cut is a **normal** operating mode. Every disk write must survive it |
| C3 | Processes managed natively by systemd. No containers |
| C4 | Languages: Go for services, C++/Qt/QML for the screen, Python only for dev tools (never installed on the car) |
| C5 | No CI. `scripts/check.sh` is run locally and must pass before merging |
| C6 | Existing `mosquitto` (port 1883, bridged over Tailscale to pitstop) and Tailscale stay. Pitstop reads topic **`messages`** |
| C7 | One DBC source: the `CAN-DATABASE` repo cloned into `can-db/` by `scripts/sync.sh` (`can_db.main_dbc` in `perla.yaml`) |

## 3. Principles

1. **`can-bridge` is the only process that touches CAN.** Everything else gets frames
   from its gRPC `Subscribe` stream and sends via its `Transmit` RPC.
2. **gRPC is the only transport between services** ([ADR 0002](adr/0002-grpc-only-transport.md)).
   MQTT is used only at the edge, to hand data to the pitstop mosquitto.
3. **Producers cache the latest value and stream changes.** Every streaming server
   sends its cached latest value of each subscribed item immediately on subscribe,
   then live updates (the pattern in `services/can-bridge/server/broker.go`). This
   replaces MQTT retained messages.
4. **Pure core, thin shell.** Domain logic is pure functions / state machines fed with
   (message, now). No network, disk or wall clock inside a core. Cores are tested with
   plain table tests and an injected clock.
5. **One place per domain rule.** E.g. "StatusFlags bit 6 = frozen JK reading" lives
   only in the battery core.
6. **Freshness is data.** Every derived value carries the source time of the CAN
   frame it came from. Consumers judge age; stale values never pose as fresh.
7. **Intervals use the monotonic clock only** (`received_mono_ns`, added to
   `can.v1.Frame`). Wall clock is for humans and log timestamps.
8. **Bounded queues everywhere**, with an explicit overflow policy and a counter.
9. **Failure is local.** Every service starts without any other service running and
   reconnects forever with backoff. No `Requires=`/`BindsTo=` between app units.
10. **Every disk write is atomic or recoverable** (tmp + fsync + rename, or
    append + `.part` + recovery on start).

## 4. Components

```mermaid
flowchart LR
    CAN[(can0)] <--> BR["can-bridge<br/>gRPC :50051"]
    BR -- Subscribe --> VS["vehicle-state<br/>gRPC :50052"]
    BR -- Subscribe --> LOG[data-logger] --> CSV[(CSV logs)]
    CSV --> ARC["data-archiver<br/>(timer)"] --> PQ[(Parquet)]
    BR -- Subscribe --> UP[telemetry-uplink] -- "MQTT QoS1<br/>topic messages" --> MQ[(mosquitto :1883)] -- bridge --> TS([Tailscale → pitstop])
    HM["health-monitor<br/>gRPC :50053"]
    BR & VS & LOG & UP & ARC -. "Report (perlakit/status)" .-> HM
    HM -- Watch SystemHealth --> VS
    VS -- "Subscribe(DISPLAY)" --> DASH["dashboard (future, out of scope)"]
```

| Component | Status | One-line responsibility |
|---|---|---|
| `can-bridge` | exists | SocketCAN ⇄ gRPC; decodes/encodes with the DBC; per-ID latest-frame cache |
| `data-logger` | exists | Writes every frame to rotating CSV (`raw/`, `signals/`) |
| `data-archiver` | exists | Timer job: merges closed CSVs into sorted zstd Parquet; enforces disk budget |
| `telemetry-uplink` | exists | Batches frames as legacy JSON and publishes to local mosquitto, topic `messages` |
| `vehicle-state` | exists | Computes speed, odometer, battery, energy, faults, vehicle status and display state; streams them over gRPC |
| `health-monitor` | exists | Collects status reports from all services + system metrics; streams `SystemHealth` |
| `perlakit` (`services/internal/perlakit/`) | exists (library) | Shared Go plumbing: bridge client, logging, systemd notify, clock, freshness, atomic file, status reporter |
| `dashboard` | out of scope | Will later consume `vehicle-state` `Subscribe(DISPLAY)` |

### 4.1. Addresses and ports (`endpoints` in `perla.yaml`)

| Service | Listens | Connects to |
|---|---|---|
| `can-bridge` | `localhost:50051` | `can0` (`can.interface`), health-monitor |
| `vehicle-state` | `localhost:50052` | can-bridge, health-monitor |
| `health-monitor` | `localhost:50053` | systemd/sysfs/netlink (read-only) |
| `data-logger`, `telemetry-uplink`, `data-archiver` | — | can-bridge, health-monitor (+ mosquitto for uplink) |

All gRPC is plaintext on loopback (no TLS/auth; loopback only).

## 5. Contracts (`proto/perla/`)

Generated by `scripts/generate.sh` (buf) into `services/grpc-gen/` (Go) and
`tools/grpc-gen/` (Python). Never committed. `buf lint` (STANDARD) and
`buf breaking` (FILE) run in `scripts/check.sh`.

| File | Package | Contents | Status |
|---|---|---|---|
| `can/v1/can.proto` | `can.v1` | `CanBridgeService{Subscribe, Transmit}`, `Frame` (incl. `received_mono_ns`), `Signal` | exists; empty-`ids` = all documented |
| `common/v1/common.proto` | `common.v1` | `Header`, `Freshness` | exists; header semantics documented (plan task 10) |
| `vehicle/v1/vehicle.proto` | `vehicle.v1` | `Speed`, `Odometer`, `VehicleStatus` | exists, produced by `vehicle-state` |
| `battery/v1/battery.proto` | `battery.v1` | `BatteryPack`, `EnergyWindow` | exists (`EnergyWindow` revised in plan task 10: unrounded, `coverage`, `interval_s`) |
| `faults/v1/faults.proto` | `faults.v1` | `Fault`, `ActiveFaults`, `FaultEvent` | exists, produced by `vehicle-state` |
| `display/v1/display.proto` | `display.v1` | `DisplayState` and views | exists, produced by `vehicle-state` |
| `health/v1/health.proto` | `health.v1` | `ServiceHealth`, `SystemHealth`, `HealthService{Report, Watch}` | exists |
| `state/v1/state.proto` | `state.v1` | `VehicleStateService{Subscribe}` | exists |

### 5.1. `can.v1` semantics (frozen except additive changes)

- `Subscribe` is one bidirectional stream per client. `add{ids, sources}` sets the
  sources for those IDs; **`add` with an empty `ids` list subscribes to every DBC
  message ID** (plan task 01). `remove{ids}` unsubscribes.
- On every `add` the server immediately sends the latest cached frame of each added
  ID (original timestamp), then live frames. The cache never expires: consumers
  judge age from the timestamp.
- `Frame.timestamp` = wall time when can-bridge received the frame.
  `int64 received_mono_ns = 6` = `CLOCK_MONOTONIC` at receive. On Linux
  `CLOCK_MONOTONIC` is shared by all processes since boot, so consumers can compare
  it with their own `clock_gettime(CLOCK_MONOTONIC)`. Cached frames from before a
  reboot cannot exist (cache is in RAM).
- Frames whose DBC message has no signals (e.g. `MPPT_NODE`, `SmallBMS_NODE` in the
  current DBC) are delivered with empty `signals` and the payload in `raw_data`.

### 5.2. `state.v1.VehicleStateService`

```
rpc Subscribe(SubscribeRequest) returns (stream StateUpdate)
SubscribeRequest { repeated Kind kinds = 1; }      // empty = all kinds
enum Kind { KIND_UNSPECIFIED, SPEED, ODOMETER, BATTERY, ENERGY, FAULTS_ACTIVE,
            FAULT_EVENT, VEHICLE_STATUS, DISPLAY }
StateUpdate { oneof value { vehicle.v1.Speed speed; vehicle.v1.Odometer odometer;
              battery.v1.BatteryPack battery; battery.v1.EnergyWindow energy;
              faults.v1.ActiveFaults faults_active; faults.v1.FaultEvent fault_event;
              vehicle.v1.VehicleStatus vehicle_status; display.v1.DisplayState display; } }
```

On subscribe the server sends the latest cached value of every requested *state*
kind (all except `FAULT_EVENT`, which is an event stream with no cache), then live
updates. Per-subscriber bounded buffer; when full, state kinds are coalesced
(latest wins per kind) and events are dropped with a counter.

### 5.3. `health.v1.HealthService`

```
rpc Report(stream ServiceHealth) returns (ReportAck)   // client-streaming, 1 msg/s
rpc Watch(WatchRequest) returns (stream SystemHealth)  // cached latest on connect, then on change + 1/s
```

A service is `OFFLINE` when its `Report` stream ends or no message arrives for
`heartbeat_timeout` (3 s). This replaces MQTT LWT. Services report through
`perlakit/status` ([ADR 0007](adr/0007-health-via-status-reporter.md)).

### 5.4. Pitstop contract (MQTT, external)

`telemetry-uplink` → local mosquitto `localhost:1883`, topic **`messages`**, QoS 1.
Payload: one JSON **array** per `send_interval` (500 ms) of legacy `update` objects:

```json
[{"type":"update","message_name":"BMSMaster_JK_Pack",
  "entry":{"signals":[{"name":"BMSMaster_JK_PackVoltage","value":98.4,"unit":"V"}],
           "timestamp":"2026-01-12T14:23:45.123456789+01:00"}}, ...]
```

Buffering toward the pitstop is mosquitto's job (bridge with QoS 1,
`cleansession false`, large `max_queued_messages`, persistence); the repo ships that
config under `deploy/mosquitto/`. **Pitstop note:** the pitstop telegraf starlark
processor currently parses one JSON object per MQTT message and must be updated to
iterate the array. That change belongs to the pitstop team (`telemetry-setup` repo)
and is not part of this plan.

### 5.5. Log file formats (developer-facing, change only via ADR)

Defined in `services/internal/datafiles/datafiles.go`:

| Kind | Path | Columns |
|---|---|---|
| raw | `<data_dir>/raw/raw_<YYYYMMDD-HHMM>[_n].csv[.part]` | `timestamp,id,data` |
| signals | `<data_dir>/signals/signals_<...>.csv[.part]` | `timestamp,frame_id,frame_name,signal_name,value,unit,label` |
| Parquet | `<archive_dir>/<kind>/<kind>_<from>_<to>[_n].parquet` | same columns, `timestamp` as TIMESTAMP(MICROS), zstd |

## 6. `vehicle-state` internals

One process, one event loop goroutine, one package per pure core:

```
services/vehicle-state/
  main.go              flags, wiring
  shell/               bridge subscription, health watch, timers, gRPC server, status
  cores.go             the single registration point; its order is the loop order
  odometer_*.go        odometer file I/O (state file, admin modes); the core stays pure
  faults_factory.go    faults flags and the errors.csv loader
  core/speed/          old docs uslugi/speed-service.md §5, rpi_utilities/speed.py
  core/odometer/       old docs uslugi/odometer-service.md §5, rpi_utilities/mileage.py
  core/battery/        old docs uslugi/battery-service.md §5, rpi_utilities/energy.py (JK rules)
  core/energy/         old docs uslugi/energy-service.md §5, rpi_utilities/energy.py
  core/faults/         old docs uslugi/fault-service.md §5, rpi_utilities/error.py
  core/vehiclestatus/  old docs uslugi/vehicle-status-service.md §5, DBC VAL_ 993/994
  core/display/        old docs uslugi/display-state-service.md §5
```

Data flow inside the process (all synchronous on the loop):

```mermaid
flowchart LR
    F[can.v1.Frame] --> SPD[speed] --> ODO[odometer] --> ENE[energy]
    F --> BAT[battery] --> ENE
    F --> FLT[faults]
    F --> VST[vehiclestatus]
    SPD & ODO & BAT & ENE & FLT & VST --> DSP[display]
    H[SystemHealth from health-monitor] --> DSP
    T((ticks 25 ms)) --> SPD & BAT & ODO & VST & FLT & DSP
```

Each core exposes `OnFrame(frame, now) []Output` / `OnTick(now) []Output` (or the
derived-input equivalent). The shell publishes outputs to the cache/stream server.
Frame and signal names come from flags with defaults matching `CAN_DB.dbc`; at
startup the shell resolves names to IDs through the shared generated DBC package
(`services/internal/candb`, plan task 04) and refuses to start on an unknown name.

Domain rules are **ported from `rpi_utilities`** (the math is copied, then improved
where the old docs identified defects):

| Rule | Source | Deliberate change |
|---|---|---|
| speed = mean(|L|,|R|) × `kmh_per_rpm` (0.02199), one motor if the other is missing | `speed.py` | motor freshness (`motor_stale_after` 300 ms) instead of "None ever seen" |
| odometer: trapezoid integration of speed | `mileage.py` | integrate on `received_mono_ns`; no integration across gaps > 1 s (P12); never silent 0 km (P4) |
| battery: drop frames with StatusFlags bit 6 or voltage ≤ 0; power = V·I | `energy.py` | keep last good value with `stale=true` + reason instead of dropping silently; `current_sign = -1` per current DBC (verify on car, §10) |
| energy window: cumulative sums, trapezoid, gap cut, interpolated window start, coverage | `energy.py` | no rounding in the service; time from `received_mono_ns` |
| faults: `*_NODE`/`*_EMCY`, code 0 = no fault | `error.py` | code 0 **clears** the fault (P5); names from optional `can-db/errors.csv` |

## 7. Shared library `perlakit`

`services/internal/perlakit/` (internal to the single Go module `services/`):

| Package | Responsibility |
|---|---|
| `bridgeclient` | Subscribe-forever to can-bridge with backoff 0.5 s → 10 s, reset after 30 s healthy; replaces the duplicated `subscribeForever`/`stream` in data-logger and telemetry-uplink |
| `logging` | journald-aware slog handler (moved from `can-bridge/internal/logging`) + rate-limited warn helper |
| `sdnotify` | `READY=1`, `WATCHDOG=1` from a liveness-checked loop, `STOPPING=1`, `STATUS=` (raw `NOTIFY_SOCKET` datagram, no cgo) |
| `clock` | `Clock` interface (`Now()` wall, `Mono()` ns); real and manual implementations |
| `freshness` | `(source_mono_ns, now_mono_ns, stale_after) → FRESH/STALE/MISSING` |
| `atomicfile` | write tmp → fsync → rename → fsync dir; read with validation |
| `status` | Reporter: counters/gauges registry, `SetState(state, reason)`, client-streams `ServiceHealth` to health-monitor every 1 s, reconnects forever, never blocks the caller |
| `grpcserve` | Common gRPC server start/stop with graceful shutdown, and a generic "latest-value cache + fan-out" broker reusable by vehicle-state and health-monitor |

Rule: `perlakit` contains no domain knowledge (no frame or signal names).

## 8. Reliability

| Mechanism | Where |
|---|---|
| `Restart=always`, `RestartSec=1–2s`, `StartLimitIntervalSec=0` | every unit |
| `Type=notify` + `WatchdogSec=5s` | can-bridge, vehicle-state, health-monitor, data-logger, telemetry-uplink (via `perlakit/sdnotify`) |
| `Wants=`/`After=` only between app units | every unit; `perla.target` groups them |
| `can0` brought up by `systemd-networkd` with `BitRate=500K`, `RestartSec=100ms` (bus-off recovery) | `deploy/systemd-networkd/` (P11) |
| CSV: `.part` + periodic fsync (`fsync_interval`, 5 s) + recovery on start | data-logger (max loss ≈ 5 s) |
| Parquet: tmp + fsync + journal + rename, flock, resume on crash | data-archiver |
| Disk budget: archiver deletes oldest Parquet when free space < threshold (never the last 24 h) | data-archiver |
| Odometer: tmp + fsync + rename + fsync dir; corrupt/missing file ⇒ `valid=false`, never 0 | vehicle-state |
| Bounded queues with drop counters | every stream (bridge 256+N per subscriber, logger 4096, uplink 60 batches, vehicle-state per subscriber) |

Read-only root, separate partitions and the hardware watchdog (old docs `05` §3.1, §4)
are optional hardening (plan task 20), not on the critical path.

## 9. Deployment and configuration

([ADR 0006](adr/0006-build-on-device-deployment.md), [ADR 0008](adr/0008-config-perla-yaml-flags.md), [ADR 0009](adr/0009-shared-config-sections.md))

- The car holds a git checkout. `scripts/update.sh [--services] [--ref <tag>]` pulls
  (or checks out a tag for rollback), syncs `can-db/`, generates, builds on the device
  and optionally reinstalls units.
- `scripts/services.sh install <name>` installs `build/<name>` as
  `/usr/local/bin/perla-<name>` and renders `services/<name>/<name>.service` (+ `.timer`)
  with `@BIN@`, `@USER@`, `@CAN_IFACE@`, `@REPO@`, `@CFG_<KEY>@` from `perla.yaml`
  `services.<name>.*` (else `defaults.*`), and the shared `@ADDR_<NAME>@` (`endpoints`),
  `@PATH_<KEY>@` (`paths`), `@JOB_PERIOD@`/`@PERIODIC_JOBS@` (`jobs`)
  ([ADR 0009](adr/0009-shared-config-sections.md)); install validates the shared values
  first. Services read **flags only**, validate them at startup and exit 2 with a clear
  message on invalid values.
- Every new service adds a `services.<name>` section to `perla.yaml` (only its own settings;
  a gRPC server also adds `endpoints.<name>`, a timer job `jobs.<name>`) and a unit
  template next to its code.
- State: `/var/lib/perla/` (`StateDirectory=perla`): `logs/`, `archive/`, `state/odometer.json`.

## 10. Open items and deferred work

| Item | Status |
|---|---|
| `can-db/errors.csv` (fault code → name) | Will arrive in a future CAN-DATABASE version. Until then faults show node + numeric code. The faults core loads the CSV if present |
| Fault frame layout | In the current DBC most `*_NODE` frames have `Error_Code` (16 bit, start 0), `Reserved` (4), `Severity` (3), `Node_Execution_Halted` (1); `*_EMCY` frames have one code signal (e.g. `LeftMotorErrorMsg`); `MPPT_NODE` and `SmallBMS_NODE` have no signals. The faults core uses `Error_Code` if present, else the first signal, else bytes 0–1 little-endian of `raw_data`. **Confirm the signal-less layout with the electronics team** (plan task 16) |
| JK current sign | Current DBC (`CM_ SG_ 140`, CAN-DATABASE master 2026-09-19) says JK current is **positive = charging**. `rpi_utilities/energy.py` assumes positive = discharge (its comment predates that DBC note). `current_sign` flag defaults to `-1` so that `current_a > 0` = discharge; **verify on the car** (plan task 14, section 3 of `docs/car-checklist.md`) |
| CAN TX safety (allowlist, rate limit, dedupe) | Deferred; no TX clients yet |
| Qt dashboard rewiring | Out of scope; contract is `Subscribe(DISPLAY)` |
| Logging derived values | Not planned; logger stays CAN-only |
| Read-only root / partitions / HW watchdog | Optional hardening (task 20) |
| Pitstop telegraf array parsing | Pitstop team (`telemetry-setup`) |

## 11. Testing strategy

| Level | What | How |
|---|---|---|
| Unit (cores) | Every rule table in the plan task files | `go test`, manual clock, no network/disk |
| Unit (shell/plumbing) | perlakit, broker/cache, CSV recovery, archiver journal | `go test` with `t.TempDir()`, in-process gRPC (`bufconn`) |
| Contract | `.proto` compatibility; names in flags exist in DBC; uplink JSON shape | `buf breaking`; `candb` lookup tests; golden JSON |
| Integration | Full stack on `vcan0`: can-bridge, health-monitor, vehicle-state, data-logger and (with `mosquitto`) telemetry-uplink, fed by the `tools/itest` frame feeder, 11 scenarios | `scripts/itest.sh` (plan task 19) |
| On car | Power-cut checks (odometer never resets, CSV recovers, archiver resumes), sign and speed checks | [`docs/car-checklist.md`](car-checklist.md) |

`scripts/check.sh` runs `go vet ./...` and `go test ./...` (added in plan task 03) in
addition to its existing build and buf checks; `scripts/check.sh --itest` also runs the
integration test (needs `vcan0`, so it is not part of the default run).
