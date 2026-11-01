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

## Generated code

Run `scripts/generate.sh`. Its output is never committed:

- `services/grpc-gen/` – Go protobuf/gRPC code
- `tools/grpc-gen/` – Python protobuf/gRPC code
- `services/**/can-dbc-gen/` – Go DBC bindings from einride `cantool` (only `CAN_API.md` is tracked)
