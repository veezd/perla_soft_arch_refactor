# Task 07: existing services adopt `perlakit`

**Goal:** can-bridge, data-logger, telemetry-uplink and data-archiver use the shared
client, logging, systemd notify/watchdog and status reporter. Remove duplicated code.

**Spec:** `docs/architecture.md` §7, §8; ADR 0007.
**Depends on:** 04, 05

## Files
- Modify: `services/{can-bridge,data-logger,telemetry-uplink,data-archiver}/main.go`.
- Delete: `services/data-logger/client.go`, `services/telemetry-uplink/client.go` (replaced by `perlakit/bridgeclient`).
- Modify: unit templates: `Type=notify`, `WatchdogSec=5` (not for the oneshot archiver), new flag `-health-addr @CFG_HEALTH_ADDR@`.
- Modify: `perla.yaml`: `health_addr: localhost:50053` in every service section.

## Per service

| Service | Logging | sdnotify | Status: state rules | Counters / gauges (names fixed) |
|---|---|---|---|---|
| can-bridge | already | READY after socket + listener open; watchdog alive = rx loop handled a read (or a 1 s read-timeout tick) in the last period | OK; DEGRADED when no frame for 3 s (bus may be silent — not FAILED) | `frames_rx`, `frames_tx`, `decode_errors`, `subscribers` (gauge), `dropped_slow_subscriber`, gauge `last_frame_age_ms` |
| data-logger | `perlakit/logging` | READY after recovery done; alive = writer loop iterated | OK; DEGRADED while bridge disconnected; FAILED just before exiting on write error | `frames_in`, `rows_raw`, `rows_signals`, `fsyncs`, `rotations`, `recovered_files`, `dropped_queue`, gauge `queue_depth` |
| telemetry-uplink | `perlakit/logging` | READY after MQTT client created; alive = main loop iterated | OK; DEGRADED when bridge or MQTT disconnected or batches dropped in last 60 s | `frames_in`, `batches_published`, `batches_acked`, `batches_dropped`, gauge `queue_batches` |
| data-archiver | `perlakit/logging` | none (oneshot) | report once at end of run: OK with counters, or FAILED with reason; then `Stop` | `files_in`, `rows`, `parquet_written`, `deleted_for_retention` (task 09), gauge `duration_s` |

can-bridge: make the rx path able to tick at least every 1 s even on a silent bus
(set `SO_RCVTIMEO` or poll with timeout) so the watchdog does not fire on a quiet bus.

## Steps
- [x] For each service: wire, then extend or add a small test where behaviour changed (bridgeclient replacement must keep the existing reconnect semantics; uplink tests must still pass).
- [ ] _(skipped by the implementing agent: needs task 06 and systemd units; see the Manual checklist scratchpad; unprivileged smoke test with a fake health server passed)_ Manual check on vcan0: stop health-monitor → all services keep working; start it → all appear OK in its `Watch` (use `grpcurl` or a tiny test client).
- [ ] _(skipped: needs systemd units, no sudo; READY/WATCHDOG pings on a silent bus verified with a fake NOTIFY_SOCKET)_ Manual check: `kill -STOP $(pidof perla-can-bridge)` → systemd restarts it within ~5 s (watchdog).
- [x] Commit `refactor(services): adopt perlakit (status, sdnotify, bridge client, logging)`.

## Acceptance
- `grep -rn "func subscribeForever" services/` returns only `perlakit/bridgeclient`.
- With all units installed, `health-monitor` `Watch` shows can-bridge, data-logger, telemetry-uplink OK.
