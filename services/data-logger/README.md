# data-logger

Background service that subscribes to **every** frame published by `services/can-bridge` over gRPC and writes it to local CSV files. These are meant to be read by people (pandas, Grafana, LibreOffice with filters) and imported into a time-series database. `services/data-archiver` later merges them into Parquet.

The logger only stores what can-bridge delivers. Frames outside the DBC and frames dropped by the bridge are the bridge's concern.

## Output

Two logs, both under `paths.logs_dir` (default `/var/lib/perla/logs`):

| Directory | One row per | Columns |
|-----------|-------------|---------|
| `raw/` | CAN frame | `timestamp,id,data` |
| `signals/` | decoded signal (every signal of a frame shares its timestamp) | `timestamp,frame_id,frame_name,signal_name,value,unit,label` |

```csv
timestamp,id,data
2026-11-02T08:15:00.123456Z,0x41,2A00F4FF
```
```csv
timestamp,frame_id,frame_name,signal_name,value,unit,label
2026-11-02T08:15:00.123456Z,0x41,Pedals_JTSN_WORKS,AccelPedal,42,%,
2026-11-02T08:15:00.123456Z,0x41,Pedals_JTSN_WORKS,Steering,-12.3,deg,
```

- `timestamp` is when can-bridge received the frame, as RFC 3339 in UTC with microseconds.
- `id` / `frame_id` is the DBC ID in hex (extended IDs without the flag bit). `data` is the payload in hex, and its length is the DLC.
- `value` is the physical value (`raw * scale + offset`). `label` is the `VAL_` description, when there is one.
- Each file has a header row and uses standard CSV quoting.

### Files and rotation

- The file being written is `<kind>_<YYYYMMDD-HHMM>.csv.part`. The time is the UTC start of its rotation period.
- At the end of the period (`rotate_interval`, default 1 h), or when the file reaches `rotate_size_mb` (default 512 MB), it is closed and renamed to `.csv`. Only `.csv` files are complete, and only those are picked up by the archiver.
- A second file in the same period (after the size cap or a restart) gets `_1`, `_2`, …
- No file is created while no frames arrive.

At the current DBC load (~820 frames/s, ~1900 signal values/s) that is about 150 MB/h of `raw` and 400 MB/h of `signals`.

## Crash resistance

| Failure | What happens |
|---------|--------------|
| PC crash / power loss | Rows are fsynced every `fsync_interval` (default 5 s), so at most that much is lost. On the next start, the leftover `.part` file has its partial last row cut and is renamed to `.csv`. A `.part` file without data rows is removed. |
| data-logger crash | systemd restarts it after 2 s (`Restart=always`, no start limit). Recovery works as above. |
| can-bridge down or restarting | The logger keeps reconnecting with backoff (0.5 s → 10 s) and logs a warning about every 5 minutes. Files are not affected. |
| Disk write error | The logger reports `FAILED`, exits with an error and systemd restarts it. |
| Writer slower than the bridge | Frames wait in a queue of 4096. When it is full new frames are dropped (counted in `dropped_queue`), the gRPC receive never waits for the disk. |
| Clean stop (`SIGTERM`) | Buffered frames are written, and the open files are fsynced and renamed to `.csv`. |

After a reconnect, can-bridge first resends the last known frame of every ID with its original timestamp. Those rows are logged again, as agreed, and can be deduplicated downstream.

## Configuration

Settings live in `perla.yaml` under `services.data-logger` (shared values in `endpoints`, `paths` and `defaults`, [ADR 0009](../../docs/adr/0009-shared-config-sections.md)) and are filled into the unit on `scripts/services.sh install`:

| Key | Flag | Default |
|-----|------|---------|
| `endpoints.can-bridge` | `-addr` | `localhost:50051` |
| `endpoints.health-monitor` | `-health-addr` | `localhost:50053` |
| `paths.logs_dir` | `-dir` | `/var/lib/perla/logs` (data-archiver reads the same key) |
| `fsync_interval` | `-fsync-interval` | `5s` |
| `rotate_interval` | `-rotate-interval` | `1h` (UTC aligned, ≥ 1m) |
| `rotate_size_mb` | `-rotate-size-mb` | `512` |
| `log_level`, else `defaults.log_level` | `-log-level` | `info` (`debug\|info\|warn\|error`) |

Invalid values exit with code 2.

## Health and watchdog

`Type=notify`, `WatchdogSec=5`: `READY=1` after the leftover `.part` files are recovered, `WATCHDOG=1`
while the writer loop iterates (at least once a second). Reported to health-monitor as `data-logger`:

| State | When |
|-------|------|
| `OK` | connected to can-bridge |
| `DEGRADED` | can-bridge disconnected (files are not affected) |
| `FAILED` | just before exiting on a write error |

Counters: `frames_in`, `rows_raw`, `rows_signals`, `fsyncs`, `rotations`, `recovered_files`, `dropped_queue`;
gauge `queue_depth`.

## Run

```bash
scripts/generate.sh && scripts/build.sh data-logger
build/data-logger -dir /tmp/perla-logs            # by hand
sudo scripts/services.sh install data-logger      # as perla-data-logger.service
scripts/services.sh logs data-logger
```

The logger subscribes with an empty `add`, which can-bridge treats as "every DBC frame" (`docs/architecture.md` §5.1).
