# Task 04: shared generated DBC package `services/internal/candb`

**Goal:** `vehicle-state` (and tests) need DBC message IDs and signal metadata by name,
but cantool output now lives in `services/can-bridge/internal/can-dbc-gen`, which
other services cannot import (Go `internal` rule is fine — it is the *path under
can-bridge* that blocks it). Move generation to a module-wide shared location and add
a name lookup.

**Spec:** `docs/architecture.md` §6.
**Depends on:** 03

## Files
- Modify: `scripts/generate.sh` — cantool output to `services/internal/candb/gen/` (package name `candbgen`); `scripts/clean.sh`, `scripts/check.sh`, `.gitignore` accordingly.
- Move: `services/can-bridge/internal/can-dbc-gen/CAN_API.md` → `services/internal/candb/CAN_API.md`; fix its stale import paths (`can-bridge/generated` → new path).
- Create: `services/internal/candb/candb.go` + `candb_test.go`.
- Modify: `services/can-bridge/main.go`, codec tests — import the new package.

## Interfaces (provided)

```
package candb
func Database() *descriptor.Database                 // from candbgen.Messages().Database()
func MessageByName(name string) (*descriptor.Message, bool)
func IDByName(name string) (uint32, bool)
func HasSignal(message, signal string) bool
func IDsWithSuffix(suffixes ...string) []uint32      // e.g. "_NODE", "_EMCY"; sorted
func ValueTable(message, signal string) map[int64]string // VAL_ entries, nil if none
```

## Steps
- [ ] Tests (table) against the real generated DBC (skip with a clear message if `can-db/` is not cloned — but `check.sh` already requires it).
- [ ] Implement; regenerate; build all.
- [ ] Commit `refactor(candb): shared generated DBC package with name lookup`.

## Test cases (against `can-db/CAN_DB.dbc`)

| # | Call | Expected |
|---|---|---|
| 1 | `IDByName("BMSMaster_JK_Pack")` | `140, true` |
| 2 | `IDByName("EngineLeft_STATIC_TPDO1")` | `ok == true` |
| 3 | `IDByName("NoSuchFrame")` | `ok == false` |
| 4 | `HasSignal("EngineLeft_STATIC_TPDO1", "LeftMotorRPM")` | true |
| 5 | `IDsWithSuffix("_NODE", "_EMCY")` | 23 IDs, includes 1120 (`MPPT_NODE`), 166 (`EngineLeft_STATIC_EMCY`) |
| 6 | `ValueTable("Dashboard_Control", "PRND")` | `{0:"P",1:"R",2:"N",3:"D"}` |

## Acceptance
- `scripts/clean.sh -y && scripts/generate.sh && scripts/build.sh` succeeds.
