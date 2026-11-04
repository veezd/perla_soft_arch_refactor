# Task 16: fault lifecycle core (`core/faults`)

**Goal:** track faults reported by CAN nodes in `*_NODE` / `*_EMCY` frames: raised,
changed, cleared. Fixes P5 (faults never cleared, screen hid them blindly after 60 s).

**Spec:** old docs `uslugi/fault-service.md` §5–§9 (state machine, rules 1–8);
`rpi_utilities/error.py`; `docs/architecture.md` §10 (frame layout).
**Depends on:** 11

## Recognition and decoding
- A frame is a fault frame when its name ends with one of `-faults-suffixes`
  (`_NODE,_EMCY`). The shell subscribes to `candb.IDsWithSuffix(...)`.
- Code: signal `Error_Code` if present; else the first signal (EMCY, e.g.
  `LeftMotorErrorMsg`); else bytes 0–1 little-endian of `raw_data` (signal-less frames
  such as `MPPT_NODE`, `SmallBMS_NODE` — **layout to confirm with electronics**; keep
  this fallback behind `-faults-raw-fallback=true`). Code must be a non-negative
  integer, else counter `bad_code`, frame ignored.
- `severity` from `Severity`, `node_halted` from `Node_Execution_Halted` when present.
- `node` = frame name without suffix (`MPPT_NODE` → `MPPT`,
  `EngineLeft_STATIC_EMCY` → `EngineLeft_STATIC`).
- Name: lookup `(frame_name, code)` then `(node, code)` in `-faults-errors-csv`
  (unit renders `@REPO@/can-db/errors.csv`; add a `@REPO@` placeholder = repo root to
  `scripts/services.sh`; the file may not exist
  yet — then `name = ""`, `name_known=false`). Expected CSV header:
  `frame_name,code,name` (code decimal or `0x` hex). If CAN-DATABASE ships a different
  layout, adapt the loader and update this file.

## State machine (per frame_name)
| From | Event | To | Event out |
|---|---|---|---|
| none | code ≠ 0 | active | RAISED |
| active | same code | active (`last_seen`, `occurrences++`) | — |
| active | other code ≠ 0 | active | CHANGED (`previous_code`) |
| active | code = 0 | none | CLEARED |
| none | code = 0 | none | — |

- `raised_unix_ns` = `source_unix_ns` of the raising frame.
- Cached frames delivered on (re)subscribe within `-faults-startup-grace` (5 s) produce
  events with `restored=true`.
- `max_active` (64): beyond it evict the oldest, counter `evicted`.
- Optional, default off: `-faults-auto-clear` (suffix=duration list) and
  `-faults-node-silence` (frame=period list) as in old spec §5 rules 6–7.

## Outputs
- `ActiveFaults` (sorted newest `raised_unix_ns` first): on every change + every 1 s.
- `FaultEvent`: on RAISED/CHANGED/CLEARED (server kind FAULT_EVENT, not cached).

## Test cases

| # | Frames for `MPPT_NODE` (Error_Code) | Expected events / active |
|---|---|---|
| 1 | 0x1234 | RAISED, active=[MPPT 0x1234] |
| 2 | 0x1234, 0x1234 | one RAISED, occurrences=2 |
| 3 | 0x1234, 0x2000 | RAISED, CHANGED(previous 0x1234) |
| 4 | 0x1234, 0 | RAISED, CLEARED, active=[] |
| 5 | 0 only | nothing |
| 6 | EMCY frame `LeftMotorErrorMsg=7` | RAISED node `EngineLeft_STATIC` code 7 |
| 7 | signal-less frame raw `34 12 …` | code 0x1234 (fallback) |
| 8 | errors.csv has `MPPT_NODE,0x1234,Overvoltage` | name "Overvoltage", name_known=true |
| 9 | errors.csv absent | name "", name_known=false, no error |
| 10 | cached frame within startup grace | RAISED with restored=true |
| 11 | 65 different nodes active | 64 active, evicted=1 |
| 12 | two nodes raised at t1<t2 | active sorted [t2, t1] |
| 13 | Error_Code = −1 or 1.5 | ignored, bad_code=1 |

## Steps
- [ ] Tests → fail → implement → wire → commit `feat(vehicle-state): fault lifecycle core`.
