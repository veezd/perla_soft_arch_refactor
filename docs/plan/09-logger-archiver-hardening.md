# Task 09: data-logger / data-archiver tests and archiver retention

**Goal:** cover the existing power-cut-safety logic with tests and stop the archive
from filling the SSD.

**Spec:** `docs/architecture.md` §5.5, §8; ADR 0005; `services/data-logger/README.md`, `services/data-archiver/README.md`.
**Depends on:** 07

## Files
- Create: `services/internal/datafiles/datafiles_test.go`.
- Create: `services/data-logger/{writer_test.go,recover_test.go}`.
- Create: `services/data-archiver/{archive_test.go,retention.go,retention_test.go}`.
- Modify: `services/data-archiver/main.go`, unit, `perla.yaml` (`min_free_pct: 15`, `max_archive_gb: 0` = no cap).
- Modify: both READMEs.

## Retention (new, runs at the end of each archiver run)
1. Compute free % of the filesystem holding `archive_dir` (`unix.Statfs`).
2. While free % < `min_free_pct` **or** (`max_archive_gb > 0` and archive size > cap):
   delete the oldest Parquet file (by the `<from>` timestamp in its name), fsync dir,
   count `deleted_for_retention`.
3. Never delete CSV files or files newer than the last 24 h; if that is not enough,
   report DEGRADED with reason `disk low, retention exhausted`.

## Test cases — `datafiles`

| # | Input | Expected |
|---|---|---|
| 1 | `FormatTime` then `ParseTime` of a time with ns | round-trips at µs precision, UTC |
| 2 | `FormatID(0x18FF50E5)` / `ParseID("0x18FF50E5")` | round-trip |
| 3 | `ParseID("zz")` | error |

## Test cases — data-logger (`t.TempDir()`)

| # | Scenario | Expected |
|---|---|---|
| 1 | Write 3 frames, close | one `raw_*.csv` and one `signals_*.csv`, no `.part`, header + rows |
| 2 | Rotation interval 1 m, frames at 00:59:59 and 01:00:01 (injected time) | two files per kind |
| 3 | Rotation by size (tiny limit) | new file with `_1` suffix |
| 4 | `.part` with torn last row (cut at every byte offset of the last row) | recovery keeps all complete rows, renames to `.csv` |
| 5 | `.part` with header only | deleted |
| 6 | fsync interval elapsed | `Sync` called (wrap file in a test double or count via a hook) |

## Test cases — data-archiver

| # | Scenario | Expected |
|---|---|---|
| 1 | 2 closed CSVs with interleaved timestamps | one Parquet per kind, rows sorted, row count = sum, CSVs deleted |
| 2 | Crash after Parquet rename but before CSV delete (simulate by leaving journal) | next run finishes: CSVs deleted, no duplicate Parquet |
| 3 | Crash before rename (`.tmp` left) | next run removes `.tmp` and redoes the work; final row count correct |
| 4 | Malformed row | skipped, counted, other rows archived |
| 5 | Lock held by another process | second run exits 0 without work |
| 6 | Retention: fake statfs reporting 10 % free, threshold 15 %, 5 Parquet files | oldest deleted until threshold met (fake recomputes after each delete) |
| 7 | Retention: only files < 24 h old | nothing deleted, DEGRADED reported |

## Steps
- [ ] Extract seams needed for testing (time source, statfs function) without changing behaviour.
- [ ] Tests → fail where behaviour is new (retention) → implement.
- [ ] Commit `test(logging): cover logger/archiver; feat(data-archiver): disk retention`.
