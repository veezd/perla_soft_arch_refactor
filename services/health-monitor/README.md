# health-monitor

Collects `ServiceHealth` reports from every Perla service, samples system metrics,
evaluates the rules below and streams one `SystemHealth` (overall state, per-service
summaries, metrics, driver warnings). Contract: `proto/perla/health/v1/health.proto`,
`docs/architecture.md` §5.3, [ADR 0007](../../docs/adr/0007-health-via-status-reporter.md).

It never restarts anything: hangs are caught by the systemd watchdog of each unit.

## API (`health.v1.HealthService`, default `localhost:50053`)

| RPC | Behaviour |
|-----|-----------|
| `Report(stream ServiceHealth) returns (ReportAck)` | One stream per service (`perlakit/status`). The first message must carry `service`, otherwise the stream is closed with `InvalidArgument`. EOF, an error or a cancelled stream marks that service `OFFLINE` at once. A newer stream of the same service takes ownership, so a late close of the old one does not mark it offline |
| `Watch(WatchRequest) returns (stream SystemHealth)` | The latest `SystemHealth` right after connecting, then every evaluation: at once on a state change or a stream start/end, otherwise every 1 s. A slow client only ever gets the newest message (`perlakit/grpcserve` broker, single cached key) |

`SystemHealth.header.service` is `health-monitor`, `header.seq` increases by 1 per
evaluation. Its consumer is vehicle-state: the display core reads every `SystemHealth` from `Watch`
(system warnings, `overall`, `data_link_ok`). health-monitor reports itself in-process (no RPC): it appears in `services`
as `health-monitor`, `OFFLINE` after the heartbeat timeout if its sampling loop stalls.

## Service state

| Observation | `services[x].state` |
|-------------|---------------------|
| Never reported | `OFFLINE` (reason `never reported`) |
| Stream closed | `OFFLINE` immediately |
| Stream open, no report for more than `-heartbeat-timeout` | `OFFLINE` |
| Stream open and fresh | the state of the last report (a `STOPPING` report shows as `STOPPING` until the stream closes, then `OFFLINE`) |
| Periodic job (`-periodic`) | judged by the time since its last report with state `OK`, **not** by the stream (between runs there is none): idle and on time = `OK`; no `OK` report for more than 3 periods = `DEGRADED` (rule 11); reporting `FAILED` during a run = `DEGRADED`. `last_run_age_s` carries that age. A job that has never reported is measured from the monitor's start |

`services` lists every expected service (flags) plus any other service that reported,
sorted by name.

## Rules (worst wins)

`overall` is the worst result. Warnings are sorted by severity (FAILED first), then code,
then service name. `Warning.severity_level` is set; the deprecated `severity` string is not.
Rules 9–11 add a warning with **empty `text`** (metrics only, nothing to show the driver),
consumers that display warnings must skip empty text.

| Code | Condition | State | `Warning.text` (driver, Polish) |
|------|-----------|-------|----------------------------------|
| 1 | a `-critical` service is OFFLINE/FAILED (one warning however many) | FAILED | Awaria systemu danych |
| 2 | `can-bridge` is `OK` and its gauge `last_frame_age_ms` > 2000 (no gauge = no verdict) | FAILED | Brak danych z magistrali CAN |
| 3 | CAN state `BUS_OFF` or interface down | FAILED | Magistrala CAN wyłączona |
| 4 | CAN state `ERROR_PASSIVE` | DEGRADED | Błędy na magistrali CAN |
| 5 | `data-logger` (in `-normal`) is OFFLINE/FAILED | DEGRADED | Zapis logów nie działa |
| 6 | another `-normal` service is OFFLINE/FAILED (one warning per service) | DEGRADED | Usługa {name} nie działa |
| 7 | CPU temperature > `-cpu-temp-warn-c` | DEGRADED | Wysoka temperatura komputera |
| 8 | under-voltage now | DEGRADED | Niskie napięcie zasilania komputera |
| 9 | data partition free < `-disk-free-warn-pct` | DEGRADED | (empty) |
| 10 | wall clock year < `-min-plausible-year` | DEGRADED | (empty) |
| 11 | periodic job overdue | DEGRADED | (empty) |
| — | any service reports `DEGRADED`, or `FAILED` without a rule above | DEGRADED | — |

`STARTING` is never a failure. A metric that could not be read (no sensor, `ip` missing)
is unknown and raises nothing; `ERROR_WARNING` is not a rule. Note that at boot, until
the critical services have connected, rule 1 holds (a never-reported service is OFFLINE).

The rules live in `rules.go` as a pure function `Evaluate(Config, Input) → SystemHealth`
(input + monotonic `now`, no I/O), see `rules_test.go`.

## System sampling (every 1 s, `sysinfo.go`)

| Metric (`SystemHealth` field) | Source |
|-------------------------------|--------|
| `cpu_temp_c` | `/sys/class/thermal/thermal_zone0/temp` (m°C) |
| `throttled_now`, `throttled_since_boot` | `/sys/devices/platform/soc/soc:firmware/get_throttled`, else `vcgencmd get_throttled`; bit 0 (under-voltage now) and bit 16 (under-voltage since boot). Neither present = false |
| `mem_available_mb` | `/proc/meminfo` `MemAvailable` |
| `data_disk_free_pct` | `statfs(-data-dir)`, `Bavail / Blocks` |
| `can_state`, `can_restarts` | `ip -details -json link show <-can-iface>`: `linkinfo.info_data.state` and `.restarts`. Interface without flag `UP` or state `STOPPED` = `IFACE_DOWN`; `ip` failing with a non-zero exit (no such device) = `IFACE_DOWN`; `ip` not runnable = unknown. vcan has no state: `ERROR_ACTIVE` when up |
| `clock_plausible` | `time.Now().Year() >= -min-plausible-year` |

Each external command has an 800 ms timeout. A source that cannot be read is logged once.

## What other services must report

health-monitor reads exactly one thing from other services besides their state:

| Service | Gauge | Used by |
|---------|-------|---------|
| `can-bridge` | `last_frame_age_ms` (ms since the bridge last received a frame; keep it fresh at least every second) | rule 2 |

## Flags

| Flag | Default | `perla.yaml` (`services.health-monitor.` unless shown in full) | Meaning |
|------|---------|--------------------------------------------|---------|
| `-addr` | `localhost:50053` | `endpoints.health-monitor` | gRPC listen address (every reporter gets the same value) |
| `-critical` | `can-bridge,vehicle-state` | `critical` | OFFLINE/FAILED ⇒ FAILED |
| `-normal` | `data-logger,telemetry-uplink` | `normal` | OFFLINE/FAILED ⇒ DEGRADED |
| `-periodic` | `data-archiver=4h` | `jobs` (unit: `@PERIODIC_JOBS@`) | `name=period` list, the same periods as the jobs' timers; 3 periods without an `OK` report ⇒ DEGRADED |
| `-heartbeat-timeout` | `3s` | `heartbeat_timeout` | no report ⇒ OFFLINE |
| `-can-iface` | `vcan0` | `can.interface` (unit: `@CAN_IFACE@`) | interface for state/restarts |
| `-data-dir` | `/var/lib/perla` | `paths.data_dir` | `statfs` target |
| `-cpu-temp-warn-c` | `80` | `cpu_temp_warn_c` | |
| `-disk-free-warn-pct` | `10` | `disk_free_warn_pct` | |
| `-min-plausible-year` | `2026` | `min_plausible_year` | |
| `-log-level` | `info` | `log_level`, else `defaults.log_level` | `debug\|info\|warn\|error` |

Invalid values exit with code 2 and a message: empty names, a name in two lists, a
periodic job also listed as critical/normal, non-positive timeout or period, disk
percentage outside 0..100, year < 1970, unknown log level, unexpected arguments.
Keep `periodic` in step with `data-archiver`'s `window`.

## Deployment

Unit template `health-monitor.service` (installed by `scripts/services.sh install
health-monitor` as `perla-health-monitor.service`, part of `perla.target`):
`Type=notify` (READY after the first evaluation; WATCHDOG pings only while the
sampling loop makes progress), `WatchdogSec=5`, `Restart=always`, `RestartSec=1`,
`StartLimitIntervalSec=0`. It runs unprivileged and no `StateDirectory`; if
`-data-dir` does not exist yet the disk metric is simply unknown. `vcgencmd` needs
access to `/dev/vcio` (group `video`) on a Raspberry Pi without the sysfs file.

## Failure modes

| Situation | Behaviour |
|-----------|-----------|
| Service restarts and reconnects before the old stream is noticed | the new stream wins, no OFFLINE blip |
| health-monitor down | reporters keep retrying without blocking their services; on restart every service is OFFLINE until it reconnects (≤ 10 s backoff) |
| `ip`/`vcgencmd` hang | killed after 800 ms |
| Sampling loop stalls | no watchdog ping, systemd restarts the unit |

## Tests

`cd services && go test ./health-monitor/...`: rules table and lifecycle tests with a
manual clock (`rules_test.go`), parsers and sampler on fixtures (`sysinfo_test.go`,
`testdata/`), report/watch over `bufconn` (`server_test.go`), flag validation
(`main_test.go`). The `ip` fixtures for vcan are recorded from `vcan0`; the real-`can0`
ones follow the documented iproute2 JSON layout and are **not** recorded from a car:
confirm with `ip -details -json link show can0` on the target.
