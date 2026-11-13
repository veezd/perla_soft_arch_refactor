# Perla

Monorepo for Perla vehicle software. Settings for the repo scripts live in
[perla.yaml](perla.yaml); put per-machine overrides in `perla.local.yaml` (ignored).

Architecture, decisions and the implementation plan: [docs/architecture.md](docs/architecture.md)
(start here), [docs/adr/](docs/adr/), [docs/plan/](docs/plan/). Acceptance on the car:
[docs/car-checklist.md](docs/car-checklist.md).

## Layout

| Path | Contents | In git |
|------|----------|--------|
| `can-db/` | DBC files, cloned from `can_db.repo`; `can_db.main_dbc` is the default one | no (only `.gitkeep`) |
| `proto/` | Protobuf definitions, source for `buf generate` | yes |
| `scripts/` | Bash scripts for operating the monorepo (setup, update, generate, check) | yes |
| `services/` | Background services run as systemd units | yes |
| `tools/` | Tools for manual testing, analysis and the integration test | yes |
| `docs/` | Architecture, ADRs, implementation plan, car checklist | yes |
| `deploy/` | systemd target and networkd config, mosquitto bridge config | yes |
| `services/*_ext/`, `tools/*_ext/` | External repos listed under `external` in `perla.yaml` | no |

## Requirements

The project targets Linux due to its dependency on the SocketCAN kernel subsystem. Run `scripts/check.sh` to verify your environment against these requirements.

### Prerequisites (Runtime & Tools)

| Tool / Runtime | Required Version | Purpose / Used By |
|----------------|------------------|-------------------|
| **Linux Kernel** | Kernel with `CONFIG_CAN` | SocketCAN (`PF_CAN`) subsystem; `vcan` kernel module required for virtual CAN simulation |
| **Go** | `>= 1.27.1` | Building and running services (pinned in `services/go.mod`) |
| **Python** | `>= 3.14` (tools root) / `>= 3.12` (subprojects) | Testing and analysis tools in `tools/` (`tools/.python-version`, `tools/pyproject.toml`) |
| **uv** | `>= 0.12.24` | Python environment and dependency manager (`tools/pyproject.toml`) |
| **Buf CLI** | v2 compatible | Protobuf linting, breaking change checks, and gRPC code generation (`buf.yaml`, `buf.gen.yaml`) |
| **yq (mikefarah)** | `v4` | YAML parser for `perla.yaml` / `perla.local.yaml` in repo scripts (Python `yq` is incompatible) |
| **Git** | Any modern version | Syncing DBC repository, external repos, and Buf breaking checks (`scripts/sync.sh`) |
| **iproute2 (`ip`)** | Any modern version | Managing CAN and vcan network interfaces (`scripts/can.sh`) |
| **systemd** | Standard systemd | Managing background services (`systemctl`, `journalctl`); `systemd-networkd` for CAN auto-start at boot |
| **cantool** | `v0.17.0` | Go DBC code generator (`go.einride.tech/can/cmd/cantool@v0.17.0`, run via `scripts/generate.sh`) |
| **can-utils** | Recommended | CAN CLI utilities (`candump`, `cansend`) for inspecting and injecting frames |
| **Display Server** | X11 / Wayland | Running GUI tools (`canbus-mock`, `canbus-viewer` via PySide6); use `QT_QPA_PLATFORM=offscreen` for headless test execution |

> **Note on CI & Containers:** The project does not use Docker/containers or automated CI (`docs/architecture.md` C3, C5). Services run natively under systemd, and code health is verified locally via `scripts/check.sh`.

### External Services & Data Sources

- **CAN Database**: The DBC file (`can-db/CAN_DB.dbc`) is synced from [Eko-Energia/CAN-DATABASE](https://github.com/Eko-Energia/CAN-DATABASE) (`ref: master` configured in `perla.yaml`) via `scripts/sync.sh`. Required to generate DBC Go bindings before building `can-bridge`.
- **can-bridge**: In-repo gRPC service (`localhost:50051`). Required at runtime by `data-logger`, `telemetry-uplink`, and `canbus-viewer`.
- **Mosquitto MQTT Broker**: Listens on `localhost:1883` by default. Required at runtime by `telemetry-uplink` to forward telemetry batches.
- **Production Hardware / Services (Vehicle)**: On the vehicle (Raspberry Pi 4B), hardware consists of an MCP2515 CAN controller on `can0` (500 kbit/s), USB SSD, and RTC (`docs/architecture.md` C1); Mosquitto bridges traffic to pitstop over Tailscale (C6). Local development uses virtual CAN (`vcan0`) and does not require this hardware.

### Configuration & Environment

- **Configuration Files**:
  - `perla.yaml`: Monorepo settings (CAN interface, bitrate, shared `endpoints`/`paths`/`jobs`/`defaults`, per-service settings, external repos).
  - `perla.local.yaml`: Optional per-machine overrides (git-ignored).
- **Environment Variables**:
  - `NO_COLOR`: Disables ANSI color output in repo scripts (`scripts/lib/common.sh`).
  - `CANBUS_VIEWER_GRPC_GEN`: Optional path override for Python gRPC stubs in `canbus-viewer` (`tools/canbus-viewer/src/canbus_viewer/core/stubs.py`).
  - `QT_QPA_PLATFORM`: Set to `offscreen` to run Qt GUI tests/tools without a display.
  - `SUDO_USER`: Read by `scripts/services.sh` to assign service user permissions.
- **Filesystem & Permissions**:
  - Root / `sudo` privileges: Required for `scripts/can.sh` (network interface management) and `scripts/services.sh` (systemd unit installation into `/etc/systemd/system` and binaries into `/usr/local/bin`).
  - Data directories: `/var/lib/perla/logs` (CSV logs) and `/var/lib/perla/archive` (Parquet archives), defined in `perla.yaml` (`paths`) and provisioned via systemd `StateDirectory=perla`.

### Build & Test Commands

- **Full Setup / Build**: Run `scripts/setup.sh` (or `scripts/sync.sh`, `scripts/generate.sh`, and `scripts/build.sh`).
- **Environment & Build Verification**: Run `scripts/check.sh` (checks dependencies, kernel CAN, protobuf breaking changes/lint, Go compilation, vet and tests).
- **Go Tests**: Run `cd services && go test ./...` (requires code generation via `scripts/generate.sh` first). `go test -tags integration ./telemetry-uplink/...` adds the MQTT tests against a real `mosquitto` binary (run by `scripts/check.sh` when it is installed).
- **Python Tests**: Run `uv run pytest` inside `tools/canbus-mock`, `tools/canbus-viewer` or `tools/itest`.
- **Full-stack integration test**: `scripts/itest.sh` (or `scripts/check.sh --itest`) starts can-bridge, health-monitor, vehicle-state, data-logger and, when `mosquitto` is installed, telemetry-uplink on `vcan0` with temp directories, feeds frames and checks 11 scenarios (plan task 19). Needs `scripts/can.sh up vcan0`, generated code and `uv`; it is not part of the default `check.sh` run.

## Scripts

Need bash, git and [mikefarah/yq](https://github.com/mikefarah/yq) v4. Run `scripts/check.sh` to see what's missing.

| Script | Purpose |
|--------|---------|
| `setup.sh [--can] [--services]` | First-time setup: check, sync, generate, deps, build (optionally CAN networkd config and service install) |
| `update.sh [--services] [--ref <tag\|commit>]` | `git pull --ff-only` (or detached checkout of a tag/commit for rollback), then sync, generate, deps, build (optionally reinstall installed services) |
| `check.sh [--itest]` | Verify dependencies, CAN, monorepo content and build health; `--itest` also runs the integration test (needs `vcan0` up) |
| `itest.sh [--build] [--keep] [--only N,N]` | Full-stack integration test on `vcan0`, no systemd, nothing outside temp dirs (see `scripts/scripts.md`) |
| `sync.sh` | Clone/fast-forward `can-db/` and external repos; repos with local changes are skipped |
| `generate.sh` | Generate gRPC code and DBC bindings |
| `build.sh [name…]` | Build Go services into `build/` |
| `services.sh install\|uninstall\|status\|restart\|logs [name…]` | Install `build/<name>` as `/usr/local/bin/perla-<name>` and `services/<name>/<name>.service` (+ optional `<name>.timer`) as `perla-<name>.service`; also installs and enables `deploy/systemd/perla.target` (`systemctl start\|stop perla.target` controls every Perla unit) |
| `mosquitto.sh install\|status\|render` | Install `deploy/mosquitto/perla-bridge.conf` as the drop-in `/etc/mosquitto/conf.d/perla-bridge.conf` (bridge to pitstop from `mosquitto.pitstop_addr`, queueing during LTE loss) and restart mosquitto; never edits `mosquitto.conf`, shows a diff when the installed drop-in differs |
| `can.sh up\|down\|status [iface]` | Bring `can.interface` up (vcan created, real CAN set to `can.bitrate`) |
| `can.sh install\|uninstall` | Install systemd-networkd config from `deploy/systemd-networkd/` so `vcan0` and every `can*` adapter come up at boot |
| `clean.sh [--all] [-y]` | Remove generated output; `--all` also empties `can-db/` and external clones |

Service unit templates may use `@BIN@`, `@CAN_IFACE@`, `@USER@`, `@REPO@`, `@CFG_<KEY>@` (from `services.<name>.<key>`, else `defaults.<key>` in `perla.yaml`), `@ADDR_<NAME>@` (`endpoints`), `@PATH_<KEY>@` (`paths`) and `@JOB_PERIOD@`/`@PERIODIC_JOBS@` (`jobs`), filled in on install (see [ADR 0009](docs/adr/0009-shared-config-sections.md)).

## Services

| Service | Purpose |
|---------|---------|
| [can-bridge](services/can-bridge/README.md) | SocketCAN ⇄ gRPC bridge, decodes frames with the DBC, stamps wall and monotonic receive time |
| [health-monitor](services/health-monitor/README.md) | Collects status reports from every service and system metrics (CPU temperature, power, memory, disk, `can0`, clock); streams `SystemHealth` with driver warnings |
| [vehicle-state](services/vehicle-state/README.md) | Computes speed, odometer, battery, energy, faults, vehicle status and display state from bridge frames in one event loop of pure cores; streams them on gRPC (`Subscribe`, latest value cached) |
| [data-logger](services/data-logger/README.md) | Logs every bridge frame to hourly CSV files (raw frames + decoded signals) |
| [data-archiver](services/data-archiver/README.md) | Every 4 h (timer) merges closed CSV logs into sorted, zstd Parquet files |
| [telemetry-uplink](services/telemetry-uplink/README.md) | Batches every bridge frame as one JSON array every 500 ms and publishes it (QoS 1, topic `messages`) to the local mosquitto broker, which bridges it to pitstop (`deploy/mosquitto/`) |

## Tools

| Tool | Purpose |
|------|---------|
| [canbus-mock](tools/canbus-mock/README.md) | Mock CAN bus: transmits generated or replayed raw frames on a SocketCAN interface (PySide6 GUI) |
| [canbus-viewer](tools/canbus-viewer/README.md) | Live viewer of the traffic seen by `can-bridge`, an ordinary gRPC client (PySide6 GUI) |
| [itest](tools/itest/README.md) | Frame feeder (raw `AF_CAN`, `vcan*` only) and gRPC assertion client used by `scripts/itest.sh` |

## Generated code

Run `scripts/generate.sh`. Its output is never committed:

- `services/grpc-gen/` – Go protobuf/gRPC code
- `tools/grpc-gen/` – Python protobuf/gRPC code
- `services/internal/candb/gen/` – Go DBC bindings from einride `cantool` (package `candbgen`, shared by all services through `services/internal/candb`; the hand-written `CAN_API.md` next to it is tracked)
