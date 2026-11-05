# can-bridge

The only process that touches the CAN bus (ADR 0001). Reads SocketCAN frames, decodes
them with the DBC and serves them over gRPC (`can.v1.CanBridgeService`); `Transmit`
encodes a frame and writes it to the bus. API semantics: `docs/architecture.md` §5.1.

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
| `-addr` | `localhost:50051` | `services.can-bridge.addr` | gRPC listen address |
| `-log-level` | `info` | `services.can-bridge.log_level` | `debug\|info\|warn\|error` |

An invalid `-log-level` exits with code 2.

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
| Frame with wrong length/format for its DBC message | dropped, warning in the journal |
| Slow gRPC client | frames for that client are dropped when its bounded queue is full (counted, warning in the journal); other clients are unaffected |

## Tests

`cd services && go test ./can-bridge/...`. `TestReceiveMonotonicTime` needs `vcan0`
(`scripts/can.sh up vcan0`) and is skipped without it.
