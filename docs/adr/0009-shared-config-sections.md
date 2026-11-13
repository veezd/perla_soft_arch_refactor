# ADR 0009: Shared settings in `perla.yaml` (endpoints, paths, jobs, defaults)

**Status:** accepted · **Date:** 2026-11-12 · **Extends:** [ADR 0008](0008-config-perla-yaml-flags.md)

## Context
ADR 0008 gave every service its own `services.<name>` section. Values that tie services
together were therefore repeated and kept in step only by comments: the health-monitor
address in 5 sections, the can-bridge address in 3, the CSV directory in data-logger and
data-archiver ("must match"), the archiver period in its timer and in health-monitor's
`periodic` ("keep in step"), `log_level` in every section. A port changed in
`perla.local.yaml` for one server silently left its clients on the old one.

Splitting `perla.yaml` into one file per service was considered and rejected: it gives
locality but spreads the shared values over more files and breaks "one file to edit per
car" from ADR 0008.

## Decision
Keep one `perla.yaml` (+ `perla.local.yaml`) and flags-only services. Add shared sections
that `scripts/services.sh install` renders into every unit that needs them:

| Section | Placeholder | Used for |
|---|---|---|
| `endpoints.<name>` | `@ADDR_<NAME>@` | a gRPC server's `-addr` and every client's address of it |
| `paths.<key>` | `@PATH_<KEY>@` | data directories shared between services |
| `jobs.<name>` | `@JOB_PERIOD@`, `@PERIODIC_JOBS@` | a timer's period and health-monitor's `-periodic` |
| `defaults.<key>` | fallback for `@CFG_<KEY>@` | settings every service has (`log_level`) |

`services.<name>` keeps only settings of that one service; a key there wins over
`defaults`. Before rendering, `install` validates the shared settings (unique ports,
`host:port`, absolute paths, known services in `jobs` and in health-monitor's
`critical`/`normal`, no `services.<name>` without a unit template) and stops on a problem;
`scripts/check.sh` runs the same check. A placeholder left unfilled stops the install, a
`services.<name>` key no template uses is reported as a warning (old keys in
`perla.local.yaml`).

## Consequences
- Moving a server to another port is one key; its clients follow on the next install.
- Unit templates use `@ADDR_*@`/`@PATH_*@` instead of per-service `@CFG_*_ADDR@`/`@CFG_*_DIR@`.
- Old per-service keys (`health_addr`, `bridge_addr`, `addr`, `data_dir`, `logs_dir`,
  `archive_dir`, `state_dir`, `periodic`, `window`) are gone; left in `perla.local.yaml`
  they are ignored with a warning and must be moved to the shared sections.
- Go flag defaults still mirror the team values (dev runs without a unit); no Go change.
- Still no runtime reload: settings reach a service only through its unit on install and
  restart (SIGHUP reload would need services to read the file, see ADR 0008).

## Alternatives
- One file per service (`services/<name>/config.yaml`): rejected, see Context. Can still be
  added later on top of this ADR (defaults next to the code, merged by `load_config`).
- YAML anchors/aliases: rejected, yq resolves them per file before merging, so an override
  in `perla.local.yaml` would not reach the aliases.
- Services reading `perla.yaml` themselves: rejected, reverses ADR 0008 for little gain.
