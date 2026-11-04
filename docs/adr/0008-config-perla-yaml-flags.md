# ADR 0008: Configuration via `perla.yaml` rendered into unit flags

**Status:** accepted · **Date:** 2026-11-04

## Context
Old docs used `/etc/perla/common.toml` + per-service TOML with `--check-config`. The
repo renders `services.<name>.*` from `perla.yaml` (+ `perla.local.yaml`) into
`@CFG_<KEY>@` placeholders in unit templates; services take flags.

## Decision
Keep it. New services (vehicle-state, health-monitor) and can-bridge get
`services.<name>` sections. Every flag has a default equal to the documented value,
is validated at startup (exit code 2 with a clear message), and domain constants
(e.g. `kmh_per_rpm`, `current_sign`, thresholds) are flags, not literals.

## Consequences
- One file to edit per car; re-run `services.sh install` after changes.
- Long `ExecStart` lines for vehicle-state; acceptable. Only non-default values need
  to appear in `perla.yaml`, but the template lists all keys for discoverability.
