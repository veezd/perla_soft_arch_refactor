# Task 18: display state core (`core/display`)

**Goal:** one `DisplayState` with everything the driver screen draws, each group with
its own freshness, published at ≤ 30 Hz with a ≥ 2 Hz heartbeat. The future Qt
dashboard will subscribe to kind `DISPLAY` only.

**Spec:** old docs `uslugi/display-state-service.md` §5–§9 (freshness table, faults
top-N, system view); ADR 0003.
**Depends on:** 06, 12–17

## Inputs (in-process)
Speed, VehicleStatus, BatteryPack, EnergyWindow, Odometer, ActiveFaults from the
cores; `SystemHealth` from the health-monitor `Watch` stream (shell input, task 11).

## Freshness (defaults; flags)
| Group | FRESH when | MISSING when | else |
|---|---|---|---|
| speed | `valid` and source age ≤ 500 ms | never received | STALE |
| gear | `gear_freshness == FRESH` | never received | STALE |
| lights | `lights_known` and `data_link_ok` | never received / `!lights_known` | STALE |
| battery | `!stale` and source age ≤ 3 s | never received | STALE |
| energy | source age ≤ 15 s | never received | STALE |
| odometer | `valid` and published age ≤ 3 s | never received or `!valid` | STALE |
| system | SystemHealth received ≤ 3 s ago | never received | STALE |

`data_link_ok` = health shows `can-bridge` OK **and** its `last_frame_age_ms` < 1000.
If health-monitor is unavailable, `data_link_ok` falls back to "a CAN frame was
processed by vehicle-state in the last 1 s" (tracked by the loop), so lights do not go
STALE just because monitoring is down.

## Other fields
- `faults.top` = first `max_faults_shown` (4) of ActiveFaults; `total_active` = len.
- `system.overall` from SystemHealth; `system.warnings` = up to 3 non-empty
  `Warning.text`, worst first.
- `header.source_*` = newest source among FRESH groups (end-to-end latency metric).

## Publishing
On any input change mark dirty; publish when dirty and ≥ `min_interval` (33 ms) since
the last publish; always publish when `max_interval` (500 ms) elapsed (heartbeat).
Counter `coalesced`.

## Flags
`-display-min-interval 33ms`, `-display-max-interval 500ms`,
`-display-stale-after-{speed 500ms,battery 3s,energy 15s,odometer 3s,system 3s}`,
`-display-max-faults 4`, `-display-max-warnings 3`.

## Test cases
- Every cell of the freshness table (one test row per cell).
- 100 input changes within 30 ms ⇒ exactly 1 publish; then 1 more after ≥ 33 ms if still dirty.
- No inputs for 2 s ⇒ ≥ 4 heartbeats.
- Faults: 6 active ⇒ top has 4 newest, total_active=6.
- Warnings: 5 warnings ⇒ 3 shown, FAILED before DEGRADED.
- health-monitor never connected ⇒ system MISSING; lights still FRESH while frames flow.

## Steps
- [ ] Tests → fail → implement → wire → commit `feat(vehicle-state): display state core`.
