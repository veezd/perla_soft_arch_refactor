# Perla

Monorepo for Perla vehicle software. Settings for the repo scripts live in
[perla.yaml](perla.yaml); put per-machine overrides in `perla.local.yaml` (ignored).

## Layout

| Path | Contents | In git |
|------|----------|--------|
| `can-db/` | DBC files, cloned from `can_db.repo`; `can_db.main_dbc` is the default one | no (only `.gitkeep`) |
| `proto/` | Protobuf definitions, source for `buf generate` | yes |
| `scripts/` | Bash scripts for operating the monorepo (setup, update, generate, check) | yes |
| `services/` | Background services run as systemd units | yes |
| `tools/` | Tools for manual testing and analysis | yes |
| `services/*_ext/`, `tools/*_ext/` | External repos listed under `external` in `perla.yaml` | no |

## Scripts

Need bash, git and [mikefarah/yq](https://github.com/mikefarah/yq) v4. Run `scripts/check.sh` to see what's missing.

| Script | Purpose |
|--------|---------|
| `setup.sh [--can] [--services]` | First-time setup: check, sync, generate, deps, build (optionally CAN networkd config and service install) |
| `update.sh [--services]` | `git pull --ff-only`, then sync, generate, deps, build (optionally reinstall installed services) |
| `check.sh` | Verify dependencies, CAN, monorepo content and build health |
| `sync.sh` | Clone/fast-forward `can-db/` and external repos; repos with local changes are skipped |
| `generate.sh` | Generate gRPC code and DBC bindings |
| `build.sh [name…]` | Build Go services into `build/` |
| `services.sh install\|uninstall\|status\|restart\|logs [name…]` | Install `build/<name>` as `/usr/local/bin/perla-<name>` and `services/<name>/<name>.service` (+ optional `<name>.timer`) as `perla-<name>.service` |
| `can.sh up\|down\|status [iface]` | Bring `can.interface` up (vcan created, real CAN set to `can.bitrate`) |
| `can.sh install\|uninstall` | Install systemd-networkd config from `scripts/networkd/` so `vcan0` and every `can*` adapter come up at boot |
| `clean.sh [--all] [-y]` | Remove generated output; `--all` also empties `can-db/` and external clones |

Service unit templates may use `@BIN@`, `@CAN_IFACE@`, `@USER@` and `@CFG_<KEY>@` (from `services.<name>.<key>` in `perla.yaml`), filled in on install.

## Services

| Service | Purpose |
|---------|---------|
| [can-bridge](services/can-bridge/) | SocketCAN ⇄ gRPC bridge, decodes frames with the DBC |
| [data-logger](services/data-logger/README.md) | Logs every bridge frame to hourly CSV files (raw frames + decoded signals) |
| [data-archiver](services/data-archiver/README.md) | Every 4 h (timer) merges closed CSV logs into sorted, zstd Parquet files |

## Generated code

Run `scripts/generate.sh`. Its output is never committed:

- `services/grpc-gen/` – Go protobuf/gRPC code
- `tools/grpc-gen/` – Python protobuf/gRPC code
- `services/**/can-dbc-gen/` – Go DBC bindings from einride `cantool` (only `CAN_API.md` is tracked)
