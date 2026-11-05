# Task 13: odometer core (`core/odometer`) + persistence + admin modes

**Goal:** total distance integrated from speed, persisted safely, never silently 0.

**Spec:** old docs `uslugi/odometer-service.md` §5–§9 (integration, triggers, start
behaviour, admin modes) — **except** the dual-slot file: use `perlakit/atomicfile`
(tmp + fsync + rename) as decided; `rpi_utilities/mileage.py` (math to copy).
**Depends on:** 12

## Rules — integration (pure core)
For each `Speed` (from the speed core):
1. If current **or** previous sample has `valid=false`: store as previous, no integration.
2. `dt = source_mono(curr) − source_mono(prev)`. If `dt ≤ 0` or `dt > max_integration_gap` (1 s): gap, no integration, counter `gaps_skipped` (fixes P12).
3. Else trapezoid: `Δkm = (v_prev + v_curr)/2 × dt / 3600 s`; `total_km += Δkm`.
4. `total_km` never decreases.

## Rules — persistence (shell side, file `<state-dir>/odometer.json`)
- Content: `{"format":1,"total_km":<float>,"written_unix_ns":<int>}`.
- Persist when `total_km − persisted_km ≥ persist_min_delta_km` (0.1) or unpersisted > 0 and `persist_max_interval` (60 s) elapsed, and on SIGTERM. Write errors: keep in RAM, retry every 5 s, status DEGRADED `persist failed`, counter `persist_errors`.
- Load at start: valid JSON, `format==1`, `0 ≤ total_km < max_plausible_km` (1e6) ⇒ `valid=true`. Missing file ⇒ `valid=false`, status FAILED `no odometer state, import required`. Corrupt ⇒ `valid=false`, FAILED `odometer state corrupted`; the corrupt file is renamed to `odometer.json.corrupt-<unix>` (never overwritten silently). While invalid, integrate from 0 (energy needs deltas) but publish `valid=false` and **never write the file** until an admin mode fixes it.
- Publish `Odometer{total_km, persisted_km, valid}` every 500 ms and right after each persist.

## Admin modes (flags on the same binary, run with the service stopped)
| Flag | Action |
|---|---|
| `--odometer-import-legacy <mileage.txt>` | parse the float from rpi_utilities `mileage.txt`, validate range, write the state file, print old/new, exit 0 |
| `--odometer-set-total-km <km>` | write the state file, print old/new, exit 0 |
| `--odometer-show` | print file contents and validity, exit 0 |

## Flags
`-odometer-persist-min-delta-km 0.1`, `-odometer-persist-max-interval 60s`,
`-odometer-max-integration-gap 1s`, `-odometer-max-plausible-km 1000000`,
`-odometer-publish-interval 500ms`.

## Test cases

| # | Inputs | Expected |
|---|---|---|
| 1 | 36 km/h constant, samples every 100 ms for 1 h | total += 36.000 km (±1e-6) |
| 2 | ramp 0→36 km/h over 10 s, 100 ms steps | trapezoid result (compute expected in test) |
| 3 | samples at t=0 and t=1500 ms (gap) | no Δ, `gaps_skipped=1` |
| 4 | gap of exactly 1000 ms | integrated |
| 5 | valid=false sample between two valid | neither interval integrated |
| 6 | duplicate source_mono | ignored |
| 7 | persist trigger: +0.1 km | write requested; +0.05 km and 60 s elapsed ⇒ write requested |
| 8 | load: file missing | valid=false, FAILED, no file created |
| 9 | load: garbage file | valid=false, file renamed `.corrupt-*` |
| 10 | load: total_km = −1 or 2e6 | invalid |
| 11 | import legacy `"12345.6789\n"` | file with 12345.6789 |
| 12 | import legacy empty / `"abc"` | exit ≠ 0, no file written |
| 13 | SIGTERM with 0.03 km unpersisted | written on shutdown |

## Steps
- [ ] Tests → fail → implement core, persistence, admin modes → wire → commit `feat(vehicle-state): odometer core with safe persistence`.

## Car migration note
Before first start on the car: stop the old `rpi_utilities`, run
`perla-vehicle-state --odometer-import-legacy /path/to/mileage.txt`, then start the unit.
