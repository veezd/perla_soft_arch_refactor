# Task 15: energy window core (`core/energy`)

**Goal:** average pack power [kW] and consumption [kWh/km] in a moving window
(15 min), with coverage and gap cutting — the `rpi_utilities` algorithm, ported 1:1
apart from the listed differences.

**Spec:** old docs `uslugi/energy-service.md` §5 (step-by-step algorithm) and §7–§9;
`/home/igor/ekoenergia/rpi_utilities/energy.py` (`_accumulate`, `_trim`,
`_window_start`, `_recalculate`, `report`) — **read the Python and copy the math**.
**Depends on:** 13, 14

## Inputs
- `BatteryPack` from the battery core: accept only `stale=false` with
  `source_mono_ns` newer than the previous accepted sample (drops repeats).
  `P = power_kw × 1000` W, `t = source_mono_ns`.
- `Odometer` from the odometer core: latest `total_km` (used even when `valid=false`;
  only deltas matter). `Δkm = max(0, km − km_prev)`.

## Algorithm (summary; Python is authoritative for details)
1. First sample: reference point, history `(t,0,0,0)`.
2. `dt = t − t_prev`. If `0 < dt ≤ max_gap` (5 s): `E += (P_prev+P)/2·dt`, `C += dt`, `D += Δkm`. Else: gap — add nothing (energy, time and distance cut together), counter `gaps`.
3. Append `(t, E, C, D)`; trim while `len>1` and `history[1].t ≤ t − interval`.
4. Window start = linear interpolation between history[0] and history[1] at `t − interval` (or history[0] if the window is not full yet).
5. `ΔE, ΔC, ΔD`; if `ΔC ≤ 0` no output. `energy_kwh = ΔE/3.6e6`; `avg_power_kw = ΔE/ΔC/1000`; `consumption_kwh_per_km = energy_kwh/ΔD` only if `ΔD ≥ min_distance_km` (0.01); `coverage = min(1, ΔC/interval)`; `interval_s`.
6. Publish when ≥ `report_period` (5 s, by sample time) since the last publish.
7. `header.source_*` = last accepted battery sample.

## Differences from Python (deliberate)
- No rounding (Python rounds to 3–4 decimals; tests compare with tolerance).
- Time from `source_mono_ns`, not `time.monotonic()` at processing.
- No signal buffering (battery core supplies whole-frame samples).

## Flags
`-energy-interval 900s`, `-energy-report-period 5s`, `-energy-max-gap 5s`, `-energy-min-distance-km 0.01`.

## Test cases (port and extend `rpi_utilities` energy tests)

| # | Scenario | Expected |
|---|---|---|
| 1 | constant 2 kW, 1 sample/s for 20 min | avg_power_kw=2.0, coverage=1, energy_kwh=0.5 (15 min) |
| 2 | first 60 s only | coverage=60/900, avg 2.0 |
| 3 | load step 1→3 kW at t=10 min, read at t=20 min | interpolated window → avg matches analytic value (compute in test) |
| 4 | 10 s gap (> max_gap) | gap cut; energy and coverage exclude it; `gaps=1` |
| 5 | 4 s gap (< max_gap) | integrated |
| 6 | stationary (Δkm=0) | consumption unset |
| 7 | 2 kW, 30 km/h for 15 min (7.5 km) | consumption = 0.5/7.5 kWh/km |
| 8 | negative power (MPPT) | negative avg, no error |
| 9 | odometer goes down | Δkm=0 |
| 10 | stale battery samples | ignored, counter `samples_rejected_stale` |
| 11 | repeated sample (same source_mono) | ignored, `samples_duplicate` |
| 12 | report period | outputs at most every 5 s of sample time |

## Steps
- [x] Tests → fail → implement → wire → commit `feat(vehicle-state): energy window core`.
