# Architecture Decision Records

Format: **Context → Decision → Consequences → Alternatives**. An accepted ADR is
never edited; a changed decision is a new ADR that supersedes it.

The previous design's ADRs live in
`/home/igor/ekoenergia/perla_refactor_docs/docs/adr/` (referred to as "old ADR NNNN").

| No | Title | Status | Supersedes |
|---|---|---|---|
| [0001](0001-go-can-bridge-replaces-rust-bridge.md) | Go `can-bridge` replaces the Rust `dbc-can-bridge` | accepted | old constraint C1, old ADR 0004 (WS part) |
| [0002](0002-grpc-only-transport.md) | gRPC is the only inter-service transport | accepted | old ADR 0001, old ADR 0003 |
| [0003](0003-consolidated-vehicle-state.md) | One `vehicle-state` service with pure cores per domain | accepted | old ADR 0008, old ADR 0006 (display-state as a separate service) |
| [0004](0004-pitstop-json-batches-on-messages.md) | Pitstop gets JSON batches on topic `messages` via local mosquitto | accepted | old ADR 0004 |
| [0005](0005-csv-logs-parquet-archive.md) | CSV logs with `.part` recovery, periodic Parquet archive | accepted | old ADR 0007 |
| [0006](0006-build-on-device-deployment.md) | Deployment by git checkout and build on the device | accepted | old docs 06 §5 (release artifacts) |
| [0007](0007-health-via-status-reporter.md) | Health via a shared status reporter streaming to `health-monitor` | accepted | old docs 03 §6 (heartbeat + LWT) |
| [0008](0008-config-perla-yaml-flags.md) | Configuration via `perla.yaml` rendered into unit flags | accepted, extended by 0009 | old docs 06 §2 (`/etc/perla/*.toml`) |
| [0009](0009-shared-config-sections.md) | Shared settings in `perla.yaml` (endpoints, paths, jobs, defaults) | accepted | per-service copies of shared values (ADR 0008 sections) |

Still valid from the old set: old ADR 0002 (Protobuf for contracts) and old ADR 0005
(Go for services, C++/Qt for the screen, Python only for tools).
