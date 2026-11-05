# Task 11: `vehicle-state` service skeleton

**Goal:** a running, deployable `vehicle-state` with the shell, the event loop, the
cache/stream server and an empty set of cores, so tasks 12–18 only add cores.

**Spec:** `docs/architecture.md` §6; ADR 0003.
**Depends on:** 04, 07, 10

## Files
- Create: `services/vehicle-state/main.go`, `shell/{loop.go,server.go,inputs.go,config.go}`, `core/core.go`, `README.md`, `vehicle-state.service`, tests.
- Modify: `perla.yaml` (`services.vehicle-state`).

## Design

```
core/core.go
  type Output = *state.v1.StateUpdate
  type FrameCore interface { Frames() []string; OnFrame(f *can.v1.Frame, nowMono int64) []Output }
  type TickCore  interface { OnTick(nowMono int64) []Output }
  // Derived inputs (speed → odometer, battery+odometer → energy, all → display) are
  // passed by the loop: the loop feeds each core's outputs to the cores that consume
  // them, in a fixed order (speed, battery, odometer, energy, faults, vehiclestatus,
  // display). Each core declares what it consumes via a small typed method, e.g.
  // odometer.OnSpeed(*vehicle.v1.Speed, nowMono).
```

- **Inputs:** one `perlakit/bridgeclient` subscription with the union of all cores'
  frame IDs (resolved by name through `candb`; unknown name ⇒ exit 2 listing it) plus
  every `*_NODE`/`*_EMCY` ID for faults. Frames go into a bounded channel (4096,
  drop-oldest, counter `dropped_frames`).
- **Health input:** `HealthService.Watch` client (reconnect forever) → loop event.
- **Loop:** single goroutine; select over frames, health, a 25 ms ticker (cores keep their own periods; display needs ~33 ms granularity), ctx. Every
  event: call cores, publish outputs, set `Header` (`service`, `seq` per kind,
  `published_*`) in one place. Marks liveness for `sdnotify.Watchdog`.
- **Server:** `perlakit/grpcserve.Broker[state.Kind, *StateUpdate]` with
  `Cached = kind != FAULT_EVENT`, buffer 256 per subscriber. `Subscribe` registers on
  `-addr`.
- **Status:** OK when bridge connected and frames arrive; DEGRADED otherwise; counters
  `frames_in`, `dropped_frames`, `outputs`, gauge `subscribers`.

## Flags (base; cores add theirs)

| Flag | Default |
|---|---|
| `-addr` | `localhost:50052` |
| `-bridge-addr` | `localhost:50051` |
| `-health-addr` | `localhost:50053` |
| `-state-dir` | `/var/lib/perla/state` |
| `-log-level` | `info` |

## Unit
`Type=notify`, `WatchdogSec=5`, `Restart=always`, `RestartSec=1`,
`StateDirectory=perla perla/state`, `Nice=-5`, `Wants/After=perla-can-bridge.service`,
`WantedBy=perla.target`, `TimeoutStopSec=10` (odometer flush on SIGTERM).

## Test cases (shell, with a fake core and bufconn fake bridge)

| # | Scenario | Expected |
|---|---|---|
| 1 | Fake core declares frame `EngineLeft_STATIC_TPDO1` | bridge receives `add{ids:[422]}` (+ fault IDs) |
| 2 | Unknown frame name in a core flag | process config error, exit code 2 |
| 3 | Fake core returns one Speed output per frame | gRPC client `Subscribe([SPEED])` receives it with `header.seq` 1, 2, … |
| 4 | Client subscribes after outputs were produced | first message is the cached latest |
| 5 | Client `Subscribe([])` | receives every cached kind |
| 6 | Bridge stream drops | status DEGRADED, reconnect, frames resume |
| 7 | SIGTERM (ctx cancel) | cores' `Shutdown` hooks called before exit (needed by odometer) |

## Steps
- [ ] Tests → fail → implement; README; unit; perla.yaml.
- [ ] Commit `feat(vehicle-state): service skeleton with streaming state server`.
