# can-bridge

The only process that touches the CAN bus (ADR 0001). Reads SocketCAN frames, decodes
them with the DBC and serves them over gRPC (`can.v1.CanBridgeService`); `Transmit`
encodes a frame and writes it to the bus. API semantics: `docs/architecture.md` §5.1.
Code structure and invariants: [docs/architecture.md](docs/architecture.md); refactoring
candidates: [docs/architecture-review.md](docs/architecture-review.md).

## Subscribe

`add{ids, sources}` with an **empty `ids` list subscribes to every DBC message ID** (a client
that wants only some frames lists them; vehicle-state sends `remove{}` instead of an empty `add`
when it has none). IDs not in the DBC are ignored with a warning. Every `add` first delivers the
latest cached frame of each added ID (original timestamps), then live frames; `remove{ids}`
unsubscribes.

## Timestamps

Every received frame carries two receive times, both taken in the receive loop right
after `recvmsg`:

| Field | Clock | Use |
|-------|-------|-----|
| `timestamp` | wall time | logs, pitstop; can jump (RTC, NTP) |
| `received_mono_ns` | `CLOCK_MONOTONIC` (ns since boot) | ages, gaps, freshness, integration; compare with your own `clock_gettime(CLOCK_MONOTONIC)` |

`received_mono_ns` is 0 when unknown (e.g. in `TransmitRequest`). A DBC message without
signals (`*_NODE`) is delivered with empty `signals` and the payload in `raw_data`.

## Flags

| Flag | Default | `perla.yaml` | Meaning |
|------|---------|--------------|---------|
| `-i` | `vcan0` | `can.interface` | SocketCAN interface (`can*`, `vcan*`) |
| `-addr` | `localhost:50051` | `endpoints.can-bridge` | gRPC listen address (its clients get the same value) |
| `-health-addr` | `localhost:50053` | `endpoints.health-monitor` | health-monitor gRPC address |
| `-log-level` | `info` | `services.can-bridge.log_level`, else `defaults.log_level` | `debug\|info\|warn\|error` |

Every flag is validated at startup and an invalid value exits with code 2 (ADR 0008):
- `-log-level`;
- `-i`: a valid Linux interface name, 1–15 bytes, no whitespace, `/` or `:`. Any name is accepted, not
  only `can*` or `vcan*`, because a real adapter can be called anything, for example `slcan0`;
- `-addr` and `-health-addr`: `host:port`, where the port is 1–65535 or a service name.

Whether the interface exists is not checked at startup: a missing adapter is a runtime error
(exit 1, retried).
A non-loopback `-addr` only logs a warning, because `Transmit` has no authentication (ADR 0002).
gRPC requests are limited to 64 KiB.

## Health and watchdog

The unit is `Type=notify` with `WatchdogSec=5` (`perlakit/sdnotify`). `READY=1` is sent once the
CAN socket and the gRPC listener are open. The receive loop wakes at least every 1 s even on a silent
bus, and `WATCHDOG=1` is pinged only while it made progress since the last ping, so a stuck loop gets
the process restarted by systemd within a few seconds (a quiet bus does not).

State reported to health-monitor (`perlakit/status`, service `can-bridge`):

| State | When |
|-------|------|
| `OK` | from start; a silent bus is fine for the first 3 s |
| `DEGRADED` | no frame for 3 s or more (the bus may simply be silent, so never `FAILED`) |
| `FAILED` | just before the process exits on a fatal error (interface down, listen failure) |

| Name | Kind | Meaning |
|------|------|---------|
| `frames_rx` | counter | every frame read from the socket, including RTR and frames sent from this host (loopback) |
| `frames_tx` | counter | frames written by `Transmit` |
| `decode_errors` | counter | frames of a known ID that do not match the DBC (unknown IDs are normal and not counted) |
| `dropped_slow_subscriber` | counter | frames dropped for slow gRPC clients (all clients together) |
| `rx_kernel_dropped` | counter | frames dropped by the kernel before can-bridge read them (full socket receive queue, `SO_RXQ_OVFL`) |
| `subscribers` | gauge | active `Subscribe` streams |
| `last_frame_age_ms` | gauge | age of the last frame; before the first frame, age since start |

## Deployment

Unit template `can-bridge.service`, installed by `scripts/services.sh install can-bridge`
as `perla-can-bridge.service`, part of `perla.target`. It runs unprivileged (AF_CAN raw
sockets need no capability on Raspberry Pi OS) with `Nice=-10` and `CPUWeight=1000`.
The interface itself is brought up by systemd-networkd (`scripts/can.sh install`,
`deploy/systemd-networkd/`, bitrate from `can.bitrate`).

## Failure modes

| Situation | Behaviour |
|-----------|-----------|
| Interface missing or down at start | exits 1, systemd restarts it every 1 s (`StartLimitIntervalSec=0`) until it exists |
| Interface goes down while running | receive returns an error, process exits 1, restarted as above |
| Frame ID not in the DBC | dropped silently |
| Frame with wrong length/format for its DBC message | dropped and counted in `decode_errors`; at most one warning per frame ID per 10 s in the journal |
| Receive loop too slow for the bus (kernel socket queue full) | frames lost before can-bridge sees them, counted in `rx_kernel_dropped` |
| Slow gRPC client | frames for that client are dropped when its bounded queue is full (counted in `dropped_slow_subscriber`, warning in the journal); other clients are unaffected |
| Receive loop stuck | watchdog pings stop, systemd restarts the unit after `WatchdogSec` |
| health-monitor down | the reporter retries in the background; can-bridge is not affected |
| A gRPC client stops reading during a stop or restart | open calls get 2 s to finish, then connections are closed (the stop never waits for systemd's timeout) |

## Tests

`cd services && go test -race ./can-bridge/...` (needs `scripts/sync.sh` and `scripts/generate.sh` first).
The whole frame path (decode, classification, publish, Transmit, health) is tested with the in-memory bus
`internal/bridge/bridgetest`, so no `vcan0` is needed. Only the SocketCAN adapter tests in
`internal/canbus` (`TestReceive*`) need `vcan0` (`scripts/can.sh up vcan0`) and are skipped without it.
