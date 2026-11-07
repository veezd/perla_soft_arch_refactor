# Task 17: vehicle status core (`core/vehiclestatus`)

**Goal:** gear, headlights, turn signals and hazard as semantic enums.

**Spec:** old docs `uslugi/vehicle-status-service.md` §5–§9; DBC `VAL_ 993`, `VAL_ 994`.
**Depends on:** 11

## Inputs (CAN-DATABASE master)
| Frame | Signal | VAL_ | Cycle |
|---|---|---|---|
| `Dashboard_Control` (993) | `PRND` | 0 P, 1 R, 2 N, 3 D | 100 ms |
| `Dashboard_Lights` (994) | `Headlights` | 0 OFF, 1 AUTO, 2 DAY, 3 NIGHT, 4 HIGHBEAMS | event-driven (`GenMsgCycleTime 0`) |
| | `TurnSignal_Left` / `TurnSignal_Right` | 0 OFF, 1 ONCE, 2 ON | |
| | `Emergency` | 0 OFF, 1 ON | |

## Rules
1. Map with a table in code; out-of-table value ⇒ `*_UNKNOWN`, counter `unknown_value`.
2. **Prefer the bridge's `Signal.label`** only for logging; the mapping is by numeric value.
3. `gear_freshness`: FRESH when the last `Dashboard_Control` is ≤ `gear_stale_after`
   (500 ms) old, else STALE; MISSING before the first frame.
4. Lights are event-driven: their age means nothing. `lights_known=false` until the
   first `Dashboard_Lights` frame (cached frames count).
5. Publish on any field change + every 1 s; tick re-evaluates gear freshness.

## DBC contract test
Using `candb.ValueTable`, assert that the code tables equal the DBC `VAL_` tables
(names normalized: `HIGHBEAMS` ↔ `HEADLIGHTS_HIGH_BEAMS`, etc.). A DBC change without
a code change must fail this test.

## Flags
`-status-control-frame Dashboard_Control`, `-status-gear-signal PRND`,
`-status-lights-frame Dashboard_Lights`, `-status-gear-stale-after 500ms`.

## Test cases

| # | Input | Expected |
|---|---|---|
| 1 | PRND 0..3 | P, R, N, D; FRESH |
| 2 | PRND 5 | GEAR_UNKNOWN, unknown_value=1 |
| 3 | PRND at t=0, tick t=600 ms | gear_freshness STALE, one output |
| 4 | no lights frame yet | lights_known=false |
| 5 | Headlights 0..4, 7 | OFF..HIGH_BEAMS, UNKNOWN |
| 6 | TurnSignal_Left 2, Emergency 1 | turn_left ON, hazard=true |
| 7 | same frame repeated, no change | no output until 1 s heartbeat |
| 8 | DBC contract test | passes against `can-db/CAN_DB.dbc` |

## Steps
- [x] Tests → fail → implement → wire → commit `feat(vehicle-state): vehicle status core`.
