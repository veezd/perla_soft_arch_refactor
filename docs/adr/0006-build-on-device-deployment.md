# ADR 0006: Deployment by git checkout and build on the device

**Status:** accepted · **Date:** 2026-11-04

## Context
Old docs 06 §5 specified cross-compiled release tarballs, a `/opt/perla/current`
symlink, automatic health-checked rollback and a read-only root with partitions. The
repo already has `scripts/setup.sh`, `update.sh` (git pull --ff-only + sync + generate
+ build), `services.sh install` rendering unit templates.

## Decision
Keep build-on-device from a git checkout. Add `scripts/update.sh --ref <tag|commit>`
for rollback, a `perla.target` grouping all units, the missing `can-bridge` unit and
`systemd-networkd` config for `can0`. Read-only root, partitions and hardware watchdog
are optional hardening (plan task 20).

## Consequences
- Simple, already working; no release tooling to build.
- Updating needs Go/buf on the car and network for `go mod download` (cached after
  first build). Rollback is manual (`--ref`), not automatic.
- The root filesystem stays writable; power-cut safety relies on ext4 journaling and
  the app-level atomic writes.

## Alternatives
| Alternative | Why not |
|---|---|
| Release artifacts + symlink + auto rollback | More tooling than the team needs now; can be added later |
