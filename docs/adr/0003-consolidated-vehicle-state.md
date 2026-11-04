# ADR 0003: One `vehicle-state` service with pure cores per domain

**Status:** accepted · **Date:** 2026-11-04

## Context
Old ADR 0008 split domain logic into seven services (speed, odometer, battery,
energy, fault, vehicle-status, display-state). Over MQTT this was cheap; over gRPC
every service is another server, address and client, and the domain data is a chain
(speed → odometer → energy, battery → energy, all → display).

## Decision
One process, `services/vehicle-state`, with one Go package per pure core
(`core/speed`, `core/odometer`, `core/battery`, `core/energy`, `core/faults`,
`core/vehiclestatus`, `core/display`) and a shell that feeds them from one event loop.
It exposes `state.v1.VehicleStateService.Subscribe(kinds[])`. The per-domain protos
(`vehicle.v1`, `battery.v1`, `faults.v1`, `display.v1`) stay as the public contract.

## Consequences
- In-process chaining: no serialization or extra hop between cores, no ordering issues.
- One unit, one config section, one health report.
- Shared fate: a panic in one core stops all. Mitigation: cores are pure and fully
  table-tested; systemd restarts in ~1 s; consumers see cached values age.
- Can be split later without changing the contract (kinds map 1:1 to the old topics).

## Alternatives
| Alternative | Why not |
|---|---|
| Seven services over gRPC | Address mesh, seven clients/servers for ~50 Hz of derived data |
| Middle ground (motion/power/faults/display) | Still needs cross-service chaining for energy |
