# Task 06: `health-monitor` service

**Goal:** new service that receives `ServiceHealth` reports from every service,
collects system metrics, evaluates rules into `overall` + driver warnings and streams
`SystemHealth`.

**Spec:** `docs/architecture.md` §5.3; old docs `uslugi/health-monitor.md` §3–§5.2
(rules table; ignore §5.3 bridge restart — can-bridge now has a systemd watchdog).
**Depends on:** 05

## Files
- Create: `services/health-monitor/{main.go,server.go,rules.go,sysinfo.go,README.md,health-monitor.service}` + tests.
- Modify: `perla.yaml` (`services.health-monitor`).

## Flags (`perla.yaml` `services.health-monitor.*`)

| Flag | Default | Meaning |
|---|---|---|
| `-addr` | `localhost:50053` | listen address |
| `-critical` | `can-bridge,vehicle-state` | services whose OFFLINE/FAILED ⇒ overall FAILED |
| `-normal` | `data-logger,telemetry-uplink` | OFFLINE/FAILED ⇒ DEGRADED |
| `-periodic` | `data-archiver=4h` | name=period; no successful report for 3 periods ⇒ DEGRADED |
| `-heartbeat-timeout` | `3s` | no report ⇒ OFFLINE |
| `-can-iface` | `@CAN_IFACE@` | interface for state/counters |
| `-data-dir` | `/var/lib/perla` | `statfs` target |
| `-cpu-temp-warn-c` | `80` | |
| `-disk-free-warn-pct` | `10` | |
| `-min-plausible-year` | `2026` | |
| `-log-level` | `info` | |

## Core (pure, `rules.go`)

Input: map service → last report (+ age, stream open?), system sample. Output:
`SystemHealth`. Rules (worst wins):

| Code | Condition | State | Driver text (Polish, `Warning.text`) |
|---|---|---|---|
| 1 | critical service OFFLINE/FAILED | FAILED | „Awaria systemu danych” |
| 2 | `can-bridge` OK but its gauge `last_frame_age_ms` > 2000 | FAILED | „Brak danych z magistrali CAN” |
| 3 | CAN state BUS_OFF or iface down | FAILED | „Magistrala CAN wyłączona” |
| 4 | CAN state ERROR_PASSIVE | DEGRADED | „Błędy na magistrali CAN” |
| 5 | `data-logger` OFFLINE/FAILED | DEGRADED | „Zapis logów nie działa” |
| 6 | other normal service OFFLINE/FAILED | DEGRADED | „Usługa {name} nie działa” |
| 7 | CPU temp > warn | DEGRADED | „Wysoka temperatura komputera” |
| 8 | under-voltage now | DEGRADED | „Niskie napięcie zasilania komputera” |
| 9 | disk free < warn | DEGRADED | (metrics only, `text` empty) |
| 10 | clock implausible | DEGRADED | (metrics only) |
| 11 | periodic job overdue | DEGRADED | (metrics only) |
| — | any service DEGRADED | DEGRADED | — |

Warnings sorted by severity then code. A service that never reported is OFFLINE.

## System sampling (`sysinfo.go`, shell; parsers pure and tested)

| Metric | Source |
|---|---|
| CPU temp | `/sys/class/thermal/thermal_zone0/temp` (m°C) |
| Throttling | `/sys/devices/platform/soc/soc:firmware/get_throttled` if present, else `vcgencmd get_throttled` (bit 0 = under-voltage now, bit 16 = since boot); absent ⇒ false |
| Memory | `/proc/meminfo` `MemAvailable` |
| Disk | `unix.Statfs(data-dir)` |
| CAN state + restarts | `ip -details -json link show <iface>` → `linkinfo.info_data.state`, `restarts`; vcan has no state ⇒ ERROR_ACTIVE if up |
| Clock | `time.Now().Year() >= min-plausible-year` |

Sample every 1 s. `Watch` uses `grpcserve.Broker` with a single cached key.

## Unit
`Type=notify` (via `perlakit/sdnotify`), `WatchdogSec=5`, `Restart=always`,
`RestartSec=1`, `StateDirectory` not needed, `WantedBy=perla.target`.
health-monitor reports its own status to itself in-process (no self-RPC).

## Steps
- [ ] Rules table tests and parser tests (fixtures: `ip -json` output for vcan, can up ERROR-ACTIVE, BUS-OFF; meminfo; get_throttled values `0x0`, `0x50005`) → fail → implement.
- [ ] Server tests over `bufconn`: report stream lifecycle → OFFLINE after timeout and on stream close; Watch gets cached state on connect.
- [ ] Unit template, `perla.yaml`, README.
- [ ] Commit `feat(health-monitor): aggregate service and system health`.

## Test cases (lifecycle)

| # | Scenario | Expected `services[x].state` |
|---|---|---|
| 1 | x streams OK every 1 s | OK |
| 2 | x stream closed | OFFLINE immediately |
| 3 | x stream open but silent 3.1 s | OFFLINE |
| 4 | x reports STOPPING then closes | STOPPING, then OFFLINE |
| 5 | data-archiver last OK report 13 h ago, period 4 h | DEGRADED rule 11 |
