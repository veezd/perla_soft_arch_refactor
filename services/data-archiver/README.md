# data-archiver

Merges the closed CSV logs written by `services/data-logger` into compressed Parquet files for long-term storage, then deletes those CSVs. It runs as a `oneshot` service started by a systemd timer (default every 4 h), and can be run by hand at any time.

## What one run does

For each log kind (`raw`, `signals`):

1. Takes every closed `<logs_dir>/<kind>/*.csv`. Files still being written (`.csv.part`) are left alone.
2. Merges all of them into **one** file, sorted by timestamp: `<archive_dir>/<kind>/<kind>_<from>_<to>.parquet`. `from` and `to` are the first and last row time in UTC, to the minute, e.g. `signals_20261102-0800_20261102-1159.parquet`. If that name already exists, `_1`, `_2`, … is appended.
3. Deletes the archived CSVs.

Rows with the same timestamp (the signals of one frame) keep their CSV order. Malformed rows, such as a row cut short by a power loss, are skipped with a warning. When there is nothing to archive, the run does nothing.

## Parquet schema

zstd compression; repeated strings use dictionary encoding; `timestamp` is `TIMESTAMP(MICROS, UTC)`.

| `raw` | type | | `signals` | type |
|-------|------|-|-----------|------|
| `timestamp` | timestamp µs UTC | | `timestamp` | timestamp µs UTC |
| `id` | uint32 | | `frame_id` | uint32 |
| `data` | binary | | `frame_name` | string |
| | | | `signal_name` | string |
| | | | `value` | double |
| | | | `unit` | string |
| | | | `label` | string |

```sql
-- DuckDB reads a whole directory as one table
SELECT * FROM '/var/lib/perla/archive/signals/*.parquet' WHERE signal_name = 'Steering' ORDER BY timestamp;
```

## Crash resistance

- **Bounded memory.** Sorting is done in two passes. First, rows go into temporary one-minute bucket files next to the output. Then each bucket is loaded, sorted and appended to the Parquet file. Memory stays roughly constant however long the window is: about 110 MB peak for 9M rows in testing.
- **Crash-safe commit.** The output is written to `.<kind>.parquet.tmp` and fsynced. Then `.journal.json` records the target name and the CSVs that went in. The file is renamed, the CSVs are deleted, and the journal is removed. A crash at any step either leaves the CSVs in place for the next run, or the next run finishes the commit from the journal. Data is never archived twice and never lost.
- **No overlapping runs.** Leftover temporary files are removed at start. A lock on `<archive_dir>/.lock` stops a manual run from overlapping the timer run.
- **Independent kinds.** A failure in one kind doesn't block the other. The service exits non-zero and the CSVs stay for the next run.

## Disk retention

At the end of every run (also after a failed archiving, since a full disk is a likely cause) the archiver keeps the archive within its disk budget. While free space on the filesystem holding `archive_dir` is below `min_free_pct` (statfs), **or** `max_archive_gb` is set and the Parquet files in `raw/` and `signals/` together exceed it, it deletes the oldest Parquet file and fsyncs the directory. "Oldest" is by the `<from>` time in the file name, across both kinds. Free space is re-read after every delete.

Never deleted: CSV files, files whose window reaches into the last 24 h (`<to>` within 24 h of now), and files whose names don't match `<kind>_<from>_<to>[_n].parquet`. If the limits are still exceeded when nothing deletable is left, the run reports `DEGRADED` with reason `disk low, retention exhausted`; the next run tries again.

Each delete is logged at `warn` and counted in `deleted_for_retention`.

## Configuration

Settings live in `perla.yaml` under `services.data-archiver` (shared values in `paths`, `jobs`, `endpoints` and `defaults`, [ADR 0009](../../docs/adr/0009-shared-config-sections.md)) and are filled into the unit and timer on `scripts/services.sh install`:

| Key | Where | Default |
|-----|-------|---------|
| `paths.logs_dir` | `-logs-dir` | `/var/lib/perla/logs` (the same key data-logger writes to) |
| `paths.archive_dir` | `-archive-dir` | `/var/lib/perla/archive` |
| `jobs.data-archiver` | timer `OnUnitActiveSec` | `4h` (systemd time span; health-monitor's `-periodic` gets the same period) |
| `min_free_pct` | `-min-free-pct` | `15` (0 = no free-space threshold; must be < 100) |
| `max_archive_gb` | `-max-archive-gb` | `0` (no cap; GiB, fractions allowed) |
| `endpoints.health-monitor` | `-health-addr` | `localhost:50053` |
| `log_level`, else `defaults.log_level` | `-log-level` | `info` (`debug\|info\|warn\|error`) |

Invalid values exit with code 2.

The timer also fires 5 minutes after boot, so a run missed while the PC was off is caught up.

## Health report

A run reports once, at the end, to health-monitor as `data-archiver` (`perlakit/status`): `OK`, or
`DEGRADED` (reason `disk low, retention exhausted`, see above) or `FAILED` with the error as reason,
with counters `files_in` (CSV files consumed), `rows`, `parquet_written`, `deleted_for_retention`
and gauge `duration_s`. The reporter is stopped half a second later so the report
is delivered before the `STOPPING` message. A run skipped because another archiver holds the lock
reports nothing. health-monitor judges the job by the time since the last `OK` report.

## Run

```bash
scripts/generate.sh && scripts/build.sh data-archiver
build/data-archiver -logs-dir /tmp/perla-logs -archive-dir /tmp/perla-archive   # by hand
sudo scripts/services.sh install data-archiver     # perla-data-archiver.service + .timer
sudo systemctl start perla-data-archiver.service   # archive now
systemctl list-timers perla-data-archiver.timer
```
