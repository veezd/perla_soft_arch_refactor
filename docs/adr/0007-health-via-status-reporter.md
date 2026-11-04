# ADR 0007: Health via a shared status reporter streaming to `health-monitor`

**Status:** accepted · **Date:** 2026-11-04

## Context
Without an MQTT bus there are no heartbeat topics or LWT. Services still need to tell
someone whether they are OK, degraded or failed, with counters, and the driver needs
system warnings.

## Decision
Every service links `perlakit/status`, a reporter that client-streams
`health.v1.ServiceHealth` to `health-monitor` (`HealthService.Report`) every 1 s and
on state change. The stream ending or going silent for 3 s marks the service
`OFFLINE`. `health-monitor` adds system metrics (CPU temperature, throttling, memory,
disk, `can0` state, clock plausibility), evaluates rules and streams
`SystemHealth` (`HealthService.Watch`). Hangs are caught separately by systemd
watchdog (`perlakit/sdnotify`).

## Consequences
- One library call per service to be observable; uniform counters.
- health-monitor down ⇒ reporters keep retrying without blocking their service.
- Periodic jobs (`data-archiver`) report during their run; health-monitor judges them
  by time since last successful run.

## Alternatives
| Alternative | Why not |
|---|---|
| health-monitor polls `grpc.health.v1` on every service | Needs a server in clients-only services (logger, uplink) |
| systemd state only | No reasons, counters or degraded states |
