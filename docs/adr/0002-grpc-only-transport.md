# ADR 0002: gRPC is the only inter-service transport

**Status:** accepted · **Date:** 2026-11-04

## Context
The old design used a second mosquitto (`mosquitto-bus`, MQTT v5 + Protobuf, retained,
LWT, ACL). The implemented code went gRPC: can-bridge exposes a bidirectional
`Subscribe` stream with a latest-value cache; data-logger and telemetry-uplink are
gRPC clients. Derived data (speed, battery, faults, health, display) still needs a
fan-out mechanism.

## Decision
All service-to-service communication is gRPC on loopback. Each producer is a gRPC
server that keeps a latest-value cache per item and streams changes; on subscribe it
sends the cached values first (replacing MQTT retained). Liveness of a producer is
observed by its consumers through stream errors and by `health-monitor` through the
status stream (replacing LWT, ADR 0007). MQTT remains only at the pitstop edge.

## Consequences
- One transport, one style, one code generator; contracts checked by `buf`.
- No second broker to configure or monitor.
- Consumers must know producer addresses (configured in `perla.yaml`); there are only
  three servers (can-bridge, vehicle-state, health-monitor), so this is cheap.
- Retained/LWT/fan-out semantics are hand-written once in `perlakit/grpcserve` and
  reused, following the tested `can-bridge` broker.
- No ACL; acceptable because all endpoints are loopback-only.

## Alternatives
| Alternative | Why not |
|---|---|
| MQTT bus as in old docs | Second broker plus a gateway from gRPC frames onto the bus; two transports to reason about |
| Hybrid (frames gRPC, derived MQTT) | Same two-transport cost, little benefit with only three producers |
