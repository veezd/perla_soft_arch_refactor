# ADR 0005: CSV logs with `.part` recovery, periodic Parquet archive

**Status:** accepted · **Date:** 2026-11-04

## Context
Old ADR 0007 specified binary append-only segments with per-record CRC. The
implemented `data-logger` writes CSV (`raw/`, `signals/`) as `.csv.part`, fsyncs every
`fsync_interval` (5 s), rotates hourly or by size and repairs a torn last row on start.
`data-archiver` (timer, 4 h) merges closed CSVs into sorted zstd Parquet with a commit
journal.

## Decision
Keep the CSV + Parquet design. Add what is missing: disk-space retention in the
archiver, tests for `datafiles`, logger recovery and archiver crash-resume. The logger
stays CAN-only (no derived values).

## Consequences
- Max data loss on power cut ≈ `fsync_interval` (5 s) instead of ~1 s; accepted.
- Text logs are human-readable without tools.
- Torn-row detection is by CSV structure, not CRC; accepted for a developer backup.

## Alternatives
| Alternative | Why not |
|---|---|
| Rewrite to `.seg` segments | Working, recovered design already exists; gain is marginal |
