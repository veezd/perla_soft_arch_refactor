# Implementation plan: finish the Perla RPi architecture

> **For the executor (human or agent):** implement task by task in the order of §2.
> Read `docs/architecture.md` and the ADRs first, then your task file and the spec
> sections it points to. Agents should use `superpowers:subagent-driven-development`
> (recommended) or `superpowers:executing-plans`, and `superpowers:test-driven-development`
> inside each task. Tick the `- [ ]` boxes as you go.

**Goal:** turn the half-built repo (working `can-bridge`, `data-logger`,
`data-archiver`, `telemetry-uplink`, unused domain protos) into the system described
in `docs/architecture.md`: a fixed and deployable `can-bridge`, a shared Go library
`perlakit`, a new `health-monitor`, a new consolidated `vehicle-state` computing every
`rpi_utilities` value (plus faults, vehicle status and display state), and hardened
logging and uplink.

**Not in scope:** Qt dashboard rewiring, CAN TX safety (allowlist/rate limit),
shadow migration on the car, logging derived values, pitstop telegraf changes.

**Plan files contain no implementation code.** They contain contracts (proto sketches,
flag tables), test case tables (input → expected) and acceptance checks. The executor
writes the code.

## 1. What already exists (baseline at commit 7be56de)

| Area | State | Known defects (fixed by task) |
|---|---|---|
| `services/can-bridge` | SocketCAN rx/tx, cantool DBC codec, gRPC broker with per-ID cache, 12 tests | `add{ids: []}` subscribes to nothing (01); no unit/perla.yaml section (02); no mono timestamp (02); no watchdog/health (07) |
| `services/data-logger` | CSV `raw/` + `signals/`, `.part` + recovery, rotation, gRPC reconnect | receives nothing because of the bug above (01); no tests (09); duplicated client (07) |
| `services/data-archiver` | timer job, sorted zstd Parquet, journal-based crash resume, flock | no retention (09); no tests (09) |
| `services/telemetry-uplink` | legacy JSON batches, QoS 1, RAM queue 60 batches, 9 tests | wrong topic `telemetry/updates` (08); receives nothing (01); no MQTT test (08); no README (08) |
| `services/internal/datafiles` | shared CSV contract | no tests (09) |
| `proto/perla/*` | `can.v1` used; `common`, `vehicle`, `battery`, `faults`, `health`, `display` defined but unused | revised in 05 and 10 |
| `scripts/` | setup/update/check/sync/generate/build/services/can/clean | no `go test` in check (03); no `--ref` rollback (02) |
| `tools/canbus-mock`, `tools/canbus-viewer` | Python GUIs; mock writes to SocketCAN, viewer is a gRPC client | mock replay format ≠ logger CSV (20, optional) |

Run once before starting: `scripts/setup.sh` (needs `can-db/` cloned, buf, go, yq).
`scripts/check.sh` must pass after every task.

## 2. Order of work

| # | File | Scope | Depends on |
|---|---|---|---|
| 01 | [01-can-bridge-subscribe-all.md](01-can-bridge-subscribe-all.md) | Fix empty-`ids` subscribe; regression test | — |
| 02 | [02-can-bridge-deploy.md](02-can-bridge-deploy.md) | `received_mono_ns`; unit + `perla.yaml`; `perla.target`; `can0` via networkd; `update.sh --ref` | 01 |
| 03 | [03-perlakit-foundation.md](03-perlakit-foundation.md) | `perlakit`: logging, clock, freshness, sdnotify, atomicfile, bridgeclient; `go test` in `check.sh` | 02 |
| 04 | [04-shared-candb.md](04-shared-candb.md) | Move cantool output to `services/internal/candb`; name→ID lookup | 03 |
| 05 | [05-health-contract-and-reporter.md](05-health-contract-and-reporter.md) | `HealthService` proto; `perlakit/status`; `perlakit/grpcserve` cache broker | 03 |
| 06 | [06-health-monitor.md](06-health-monitor.md) | New `health-monitor` service | 05 |
| 07 | [07-adopt-perlakit.md](07-adopt-perlakit.md) | can-bridge, logger, uplink, archiver use perlakit (status, sdnotify, shared client, logging) | 04, 05 |
| 08 | [08-telemetry-uplink-pitstop.md](08-telemetry-uplink-pitstop.md) | Topic `messages`; mosquitto bridge config; MQTT integration test; README | 07 |
| 09 | [09-logger-archiver-hardening.md](09-logger-archiver-hardening.md) | Tests for datafiles/logger/archiver; archiver retention | 07 |
| 10 | [10-state-contracts.md](10-state-contracts.md) | `state.v1` service; revise `common`, `vehicle`, `battery`, `faults`, `display` protos | 05 |
| 11 | [11-vehicle-state-skeleton.md](11-vehicle-state-skeleton.md) | Service shell, event loop, cache + `Subscribe` server, unit | 04, 07, 10 |
| 12 | [12-core-speed.md](12-core-speed.md) | Speed core | 11 |
| 13 | [13-core-odometer.md](13-core-odometer.md) | Odometer core + persistence + admin modes | 12 |
| 14 | [14-core-battery.md](14-core-battery.md) | Battery (JK) core | 11 |
| 15 | [15-core-energy.md](15-core-energy.md) | Energy window core | 13, 14 |
| 16 | [16-core-faults.md](16-core-faults.md) | Fault lifecycle core | 11 |
| 17 | [17-core-vehicle-status.md](17-core-vehicle-status.md) | Gear/lights core | 11 |
| 18 | [18-core-display.md](18-core-display.md) | Display state aggregation | 06, 12–17 |
| 19 | [19-integration-and-acceptance.md](19-integration-and-acceptance.md) | Full-stack test on `vcan0`, car checklist, docs refresh | all above |
| 20 | [20-optional-hardening.md](20-optional-hardening.md) | RO root, partitions, HW watchdog, mock replay of logger CSV, TX safety notes | 19 (optional) |

Parallelisable once their dependencies are done: {06, 07}; {08, 09, 10}; {12, 14, 16, 17}.

```mermaid
flowchart LR
  01-->02-->03
  03-->04 & 05
  05-->06
  04 & 05-->07
  07-->08 & 09
  05-->10
  04 & 07 & 10-->11
  11-->12-->13
  11-->14
  13 & 14-->15
  11-->16 & 17
  06 & 12 & 13 & 14 & 15 & 16 & 17-->18
  18-->19-->20
```

## 3. Global rules (apply to every task)

| # | Rule | Source |
|---|---|---|
| G1 | Only `can-bridge` touches CAN; everything else uses its gRPC API | ADR 0001 |
| G2 | gRPC on loopback is the only inter-service transport; MQTT only in `telemetry-uplink` | ADR 0002 |
| G3 | Single Go module `services/` (`github.com/Eko-Energia/Perla-main/services`); shared code under `services/internal/` | repo |
| G4 | Generated code (`services/grpc-gen`, `tools/grpc-gen`, `*.dbc.go`) is never committed; run `scripts/generate.sh` | `.gitignore` |
| G5 | Proto changes are additive within `v1` (`buf breaking` must pass); removed fields become `reserved` | old ADR 0002 |
| G6 | Unit suffix in every numeric field/flag name (`_kmh`, `_kw`, `_v`, `_a`, `_ms`, `_s`, `_ns`, `_pct`, `_km`) | old docs 04 |
| G7 | Intervals, gaps, freshness and integration use the monotonic clock only (`received_mono_ns`, `clock.Mono()`) | architecture §3 |
| G8 | Domain cores are pure: input + `now` → outputs. No network, disk, goroutines or `time.Now()` inside `core/` | architecture §3 |
| G9 | Every queue is bounded; overflow policy explicit and counted in `perlakit/status` | architecture §3 |
| G10 | Config: flags only, rendered from `perla.yaml` `services.<name>.*`; validate at startup, exit 2 on invalid | ADR 0008 |
| G11 | Units: `Restart=always`, `StartLimitIntervalSec=0`, `Wants=`/`After=` only, `WantedBy=perla.target` | architecture §8 |
| G12 | Every disk write: tmp + fsync + rename + fsync dir, or `.part` + fsync + recovery | architecture §8 |
| G13 | Logs and code comments: follow the file you are editing (existing Go comments are Polish, ASCII without diacritics). New READMEs and docs in English. Driver-facing warning texts in Polish | repo |
| G14 | No new third-party Go dependency without noting it in the task's commit message. Preferred: stdlib, `google.golang.org/grpc` (incl. `test/bufconn`), `golang.org/x/sys/unix`, `golang.org/x/sync`, existing paho and parquet-go | repo |
| G15 | Commit per task, message `type(scope): summary` (e.g. `fix(can-bridge): …`, `feat(vehicle-state): …`) | — |

## 4. Task file layout

Each task file has: **Goal**, **Spec** (what to read), **Depends on**, **Files**
(create/modify), **Interfaces** (uses / provides, so neighbours agree on names),
**Steps** (TDD: write tests from the table → see them fail → implement → see them
pass → `scripts/check.sh` → commit), **Test cases** (tables), **Acceptance**.

TDD rules: a test that passes before the implementation tests nothing; fix it.
Implement only what the tests and the task text require (YAGNI).

## 5. Definition of done (every task)

1. All test tables of the task are implemented as Go (or pytest) tests and pass.
2. `scripts/check.sh` passes (build, vet, test, buf lint, buf breaking).
3. New flags have defaults equal to the documented values and appear in
   `perla.yaml` and the unit template when the service is deployed by systemd.
4. README of the touched service updated (behaviour, flags, failure modes).
5. One commit (or a short series) with a conventional message.

## 6. Reference material outside this repo

| Path | Use |
|---|---|
| `/home/igor/ekoenergia/perla_refactor_docs/docs/uslugi/*.md` | Old per-service domain specs (rules §5, edge cases §7, tests §9). Authority for domain rules only |
| `/home/igor/ekoenergia/rpi_utilities/{speed,mileage,energy,error,config}.py` | Current production math to port (copy the math, apply the listed improvements) |
| `/home/igor/ekoenergia/rpi_utilities/tools/tests/tests.py` | Existing Python tests; port relevant cases into Go tables |
| `can-db/CAN_DB.dbc` (cloned by `scripts/sync.sh` from CAN-DATABASE `master`) | The DBC to use. **Do not** use `/home/igor/ekoenergia/CAN-DATABASE`: that local copy is stale (2026-05) and lacks `Dashboard_Lights`, `BMSMaster_JK_Pack` and the VAL_ tables |
| `/home/igor/ekoenergia/telemetry-setup/telegraf/telegraf.conf` | Pitstop consumer (topic `messages`), for the pitstop note only |
