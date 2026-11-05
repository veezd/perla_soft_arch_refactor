# Task 14: battery core (`core/battery`)

**Goal:** turn `BMSMaster_JK_Pack` (ID 140, 1000 ms) into a verified `BatteryPack`.
This is the only place that knows the JK rules.

**Spec:** old docs `uslugi/battery-service.md` §5–§9; `rpi_utilities/energy.py`
(`JK_COMM_ERROR_BIT`, voltage check, `V·I`); DBC `CM_ BO_ 140`, `CM_ SG_ 140`.
**Depends on:** 11

## Rules
1. Signals: `BMSMaster_JK_PackVoltage`, `BMSMaster_JK_PackCurrent`, `BMSMaster_JK_SOC`,
   `BMSMaster_JK_SOH`, `BMSMaster_JK_StatusFlags` (names from flags). All come in one
   frame ⇒ one measurement instant; no cross-frame buffering.
2. Missing voltage/current/flags ⇒ `stale=true`, `SIGNAL_MISSING`; value fields keep
   the last good reading.
3. `StatusFlags & (1 << jk_comm_error_bit)` (bit 6) ⇒ `stale=true`, `JK_COMM_ERROR`
   (values frozen by the BMS; zeroing would look like an empty battery).
4. Voltage ≤ 0 ⇒ `stale=true`, `INVALID_VOLTAGE`.
5. Otherwise good: `current_a = current_sign × PackCurrent` so that **positive =
   discharge**; `power_kw = voltage_v × current_a / 1000` (positive = draw, negative =
   charging / regen / MPPT surplus); `soc_pct`, `soh_pct` when in 0..100 (else unset +
   counter); `stale=false`; `header.source_*` from this frame.
6. Tick (500 ms period): no frame for `battery_stale_after` (3 s) ⇒ publish once
   `stale=true`, `NO_FRESH_FRAME`.
7. A cached (snapshot) frame older than `battery_stale_after` at startup ⇒ values
   published as last known with `NO_FRESH_FRAME`.
8. `status_flags` always carries the raw flags.

## Sign of the current — verify on the car
The current DBC (CAN-DATABASE master, 2026-09-19) states: *"positive = charging,
negative = discharging"* (JK's own sign). `rpi_utilities/energy.py` computes
`V·I` as if positive = discharge. Default `-battery-current-sign -1` follows the DBC.
**Acceptance includes a car check:** with motors driving (discharging), `power_kw`
must be positive. If it is not, flip the default and record the finding in the README.

## Flags
`-battery-frame BMSMaster_JK_Pack`, `-battery-signal-{voltage,current,soc,soh,status-flags}`,
`-battery-current-sign -1` (only ±1 accepted), `-battery-jk-comm-error-bit 6`,
`-battery-stale-after 3s`.

## Test cases

| # | Frame (V, I, SOC, flags) | Expected |
|---|---|---|
| 1 | 98.0, −20.0, 80, 0 | current_a=+20, power_kw=+1.96, soc=80, stale=false |
| 2 | 98.0, +5.0, 80, 0 | current_a=−5, power_kw=−0.49 (charging) |
| 3 | good frame, then 98.0, −30, 80, 0x40 | stale=true JK_COMM_ERROR, values from frame 1 |
| 4 | 0.0, −20, 80, 0 | INVALID_VOLTAGE |
| 5 | frame without StatusFlags | SIGNAL_MISSING |
| 6 | SOC = 150 | soc unset, counter `bad_soc` |
| 7 | good frame at t=0, ticks to t=3.1 s | one NO_FRESH_FRAME output |
| 8 | startup cached frame aged 10 s | NO_FRESH_FRAME with its values |
| 9 | flags 0xBF (all but bit 6) | stale=false |

## Steps
- [ ] Tests → fail → implement → wire → commit `feat(vehicle-state): battery core`.
