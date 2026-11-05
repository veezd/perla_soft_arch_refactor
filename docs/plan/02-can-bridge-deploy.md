# Task 02: can-bridge — monotonic timestamp, deployment, `can0`, rollback

**Goal:** make can-bridge deployable like the other services, give every frame a
monotonic receive time, bring `can0` up automatically, and add tag-based rollback.

**Spec:** `docs/architecture.md` §5.1, §8, §9; ADR 0006.
**Depends on:** 01

## Files
- Modify: `proto/perla/can/v1/can.proto` — `Frame.received_mono_ns` (int64, field 6), comment: `CLOCK_MONOTONIC` ns at receive, 0 when unknown (Transmit requests).
- Modify: `services/can-bridge/internal/canbus/canbus.go` — capture `unix.ClockGettime(CLOCK_MONOTONIC)` right after `Recvmsg` and pass it to the handler next to `receivedAt`.
- Modify: `services/can-bridge/internal/codec/codec.go` — `Decode` fills `received_mono_ns`; messages with zero signals in the DBC (all `*_NODE`) decode to a `Frame` with empty `signals` and `raw_data` set (verify, add test).
- Create: `services/can-bridge/can-bridge.service` (template; see table).
- Modify: `perla.yaml` — `services.can-bridge: { addr: localhost:50051, log_level: info }` (interface comes from `can.interface` via `@CAN_IFACE@`).
- Create: `deploy/systemd/perla.target` (`Description=Perla services`, `Wants=` nothing, `WantedBy=multi-user.target`).
- Modify: `scripts/services.sh` — install/uninstall `deploy/systemd/perla.target` once; units use `WantedBy=perla.target`.
- Modify: existing units `data-logger.service`, `telemetry-uplink.service`, `data-archiver.timer` — `WantedBy=perla.target`.
- Create: `deploy/systemd-networkd/80-can0.network` (`[Match] Name=can0`, `[CAN] BitRate=500K`, `RestartSec=100ms`).
- Modify: `scripts/can.sh` — `install-networkd` subcommand that copies the file to `/etc/systemd/network/` and enables `systemd-networkd` (real adapters only; vcan unchanged).
- Modify: `scripts/update.sh` — `--ref <tag|commit>`: fetch, `git checkout --detach <ref>` instead of `pull --ff-only`, then the usual steps. Without `--ref` on a detached HEAD: refuse with a hint (`git switch main`).
- Modify: `README.md`, `scripts/scripts.md` — document the above; add telemetry-uplink to the Services table.

## can-bridge unit template

| Directive | Value |
|---|---|
| `[Unit] Wants/After` | `sys-subsystem-net-devices-@CAN_IFACE@.device` (After only), `network.target` |
| `StartLimitIntervalSec` | 0 |
| `Type` | `simple` (becomes `notify` in task 07) |
| `ExecStart` | `@BIN@ -i @CAN_IFACE@ -addr @CFG_ADDR@ -log-level @CFG_LOG_LEVEL@` |
| `User` | `@USER@`; `AmbientCapabilities=CAP_NET_RAW` only if raw CAN needs it on the target (check; on Raspberry Pi OS AF_CAN raw sockets work unprivileged) |
| `Restart` / `RestartSec` | `always` / `1` |
| `Nice` / `CPUWeight` | `-10` / `1000` (critical path) |
| `[Install] WantedBy` | `perla.target` |

## Steps
- [x] Tests for codec mono field and signal-less frames (table) → fail → implement.
- [x] Unit + scripts changes; rendering/install verified in temp dirs (`scripts/tests/deploy_test.sh`, `systemd-analyze verify`); the real `services.sh install` / `systemctl status` need root, see the Manual checklist scratchpad.
- [x] `scripts/check.sh` (buf breaking passes: additive field).
- [x] Commit `feat(can-bridge): monotonic receive time and systemd deployment`.

## Test cases

| # | Input | Expected |
|---|---|---|
| 1 | `Decode(frame, wall, mono=123456789)` | `Frame.received_mono_ns == 123456789`, `timestamp == wall` |
| 2 | Decode of a DBC message with no signals (test DB entry like `MPPT_NODE`, 8 bytes `01 02 …`) | `signals` empty, `raw_data == 01 02 …`, no error |
| 3 | `parseFrame` unchanged cases still pass | — |
| 4 | `update.sh --ref v0.0.0-nonexistent` | exits non-zero before touching the build |

## Acceptance
- Reboot a Pi with a real adapter: `can0` is up at 500 kbit/s without manual `ip link`.
- `systemctl start perla.target` starts every installed perla unit; `systemctl stop perla.target` stops them.
