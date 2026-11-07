# Task 19: full-stack integration test, car checklist, docs refresh

**Goal:** prove the whole system works together on `vcan0`, give a repeatable check
for the car, and leave the docs matching the code.

**Spec:** `docs/architecture.md` §11.
**Depends on:** all previous tasks

## Files
- Create: `scripts/itest.sh` — local full-stack run on `vcan0` without systemd:
  starts `build/can-bridge`, `health-monitor`, `vehicle-state` (temp `-state-dir` with a
  seeded `odometer.json`), `data-logger` (temp dir), `telemetry-uplink` (only if
  `mosquitto` is installed; temp broker on a free port), feeds frames, asserts, cleans up.
- Create: `tools/itest/` (Python, `uv`, uses `tools/grpc-gen`): frame feeder over
  SocketCAN (`python-can` is **not** allowed in the same env as the generated `can.v1`
  stubs — see `tools/canbus-viewer/core/dbc.py`; use raw `socket.AF_CAN` like
  `tools/canbus-mock/core/bus.py`) and gRPC assertion client for `vehicle-state` and
  `health-monitor`.
- Create: `docs/car-checklist.md`.
- Modify: `README.md` (Services table: all services; architecture link), every service README.

## Scenarios (`scripts/itest.sh`)

| # | Scenario | Assertion |
|---|---|---|
| 1 | Cold start, any order | within 5 s: health `overall` OK or DEGRADED only for "no frames"; vehicle-state Subscribe(DISPLAY) delivers |
| 2 | Feed RPM L=R=1000 at 10 Hz for 10 s | `Speed` ≈ 21.99 km/h FRESH; odometer +≈0.061 km |
| 3 | Stop RPM frames | within 400 ms speed `valid=false`; display speed STALE |
| 4 | Feed JK pack (V=98, I=−20 raw, flags 0) at 1 Hz | battery power_kw ≈ +1.96 (with default sign) |
| 5 | Flags bit 6 set | battery stale JK_COMM_ERROR; display battery STALE |
| 6 | `MPPT_NODE` code then 0 | FaultEvent RAISED then CLEARED; display faults empty after clear |
| 7 | Kill vehicle-state | health shows it OFFLINE within 3 s; restart; display returns |
| 8 | Kill can-bridge | others stay up, reconnect when it is back; logger rows resume |
| 9 | Logger | `signals_*.part` contains the fed frames |
| 10 | Uplink (if mosquitto) | a `messages` publish with a JSON array containing the fed frames |
| 11 | SIGKILL vehicle-state right after odometer persisted | on restart odometer ≥ persisted value, `valid=true` |

`scripts/check.sh` gets an optional `--itest` flag that runs it (needs vcan, so not default).

## Car checklist (`docs/car-checklist.md`)
1. `scripts/update.sh --services`; `systemctl status perla.target` all active.
2. Import odometer once (task 13 note) before enabling vehicle-state.
3. Drive: speed matches the old screen within 1 km/h; `power_kw` > 0 while accelerating (task 14 sign check).
4. Pitstop: data visible in Grafana (requires the telegraf array change).
5. Power-cut ×10 while driving (key off): after each boot `overall` OK, odometer never lower than before the cut minus 0.1 km and never `valid=false`; `.part` files recovered; archiver runs.
6. Unplug CAN adapter: warning „Brak danych z magistrali CAN”; replug: recovers without intervention.

## Steps
- [x] Write `itest.sh` + feeder/assert client; run until green.
- [x] Write checklist; refresh READMEs and `docs/architecture.md` §4 status column (all "exists").
- [x] Commit `test: full-stack integration on vcan; docs: car checklist`.
