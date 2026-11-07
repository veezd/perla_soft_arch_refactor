# Task 12: speed core (`core/speed`)

**Goal:** vehicle speed from both motor RPMs, with per-motor freshness.

**Spec:** old docs `uslugi/speed-service.md` §5–§9; `rpi_utilities/speed.py` (math to copy).
**Depends on:** 11

## Rules
1. Inputs: frame `EngineLeft_STATIC_TPDO1` signal `LeftMotorRPM`, frame
   `EngineRight_STATIC_TPDO1` signal `RightMotorRPM` (names from flags).
2. Remember per motor: rpm and `received_mono_ns`. A motor is fresh when
   `now − received_mono_ns ≤ motor_stale_after` (300 ms). Cached frames from the
   bridge snapshot follow the same rule (old frames are simply not fresh).
3. Both fresh: `speed_kmh = (|L| + |R|) / 2 × kmh_per_rpm`, `source=BOTH`.
   One fresh: `|X| × kmh_per_rpm`, `LEFT_ONLY`/`RIGHT_ONLY`. None: `valid=false`,
   `source=NONE`, `speed_kmh` = last valid value (informational).
4. `left_rpm`/`right_rpm` = raw signed values (diagnostics) when known.
5. Publish after each frame, but not more often than `min_publish_interval` (50 ms);
   also immediately when `valid` changes; and a heartbeat every 1 s.
6. On tick: if `valid` and both motors became stale, publish `valid=false` once.
7. `header.source_*` = timestamps of the newest motor frame used.
8. Missing signal in the frame or NaN/Inf ⇒ frame ignored, counter `bad_frames`.

`kmh_per_rpm` default `0.02199` (= `2π·0.35·60/(1000·6)`); rpi_utilities uses exactly
this constant (and `0.010995` for the mean). Keep the constant a flag.

## Flags
`-speed-left-frame`, `-speed-left-signal`, `-speed-right-frame`, `-speed-right-signal`,
`-kmh-per-rpm 0.02199`, `-motor-stale-after 300ms`, `-speed-min-publish-interval 50ms`.

## Consumes / provides
- Provides `vehicle.v1.Speed` to the loop (→ odometer, display, server kind SPEED).

## Test cases (t in ms, monotonic; kmh_per_rpm = 0.02199)

| # | Inputs | Expected output |
|---|---|---|
| 1 | t=0 L=1000, t=10 R=1000 | t=10: valid, BOTH, 21.99 km/h (±1e-9) |
| 2 | t=0 L=−1000, t=10 R=1000 | BOTH, 21.99 (abs values) |
| 3 | only L=500 at t=0 | LEFT_ONLY, 10.995 |
| 4 | L,R at t=0; L again at t=400; tick t=400 | LEFT_ONLY (R stale at 400) |
| 5 | L,R at t=0; ticks until t=301 | one output valid=false, NONE, speed_kmh=last valid |
| 6 | startup: cached L,R with received_mono = now−10 s | valid=false, NONE |
| 7 | 10 frames within 40 ms | ≤ 1 publish in that window (rate limit), plus the first |
| 8 | no frames for 1 s while valid=false already published | heartbeat publish at 1 s |
| 9 | frame without `LeftMotorRPM` | no output, `bad_frames=1` |
| 10 | L=NaN | ignored |

Port also the speed cases in `/home/igor/ekoenergia/rpi_utilities/tools/tests/tests.py`.

## Steps
- [x] Tests → fail → implement → wire into the loop → commit `feat(vehicle-state): speed core`.
