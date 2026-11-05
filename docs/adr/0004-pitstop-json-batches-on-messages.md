# ADR 0004: Pitstop gets JSON batches on topic `messages` via local mosquitto

**Status:** accepted · **Date:** 2026-11-04

## Context
Old ADR 0004 forwarded the Rust bridge's JSON byte for byte on topic `messages`.
The Rust bridge is gone (ADR 0001). `telemetry-uplink` already re-creates the legacy
`update` JSON from gRPC frames, batches them every 500 ms and publishes to
`telemetry/updates`. The pitstop telegraf subscribes to `messages`.

## Decision
`telemetry-uplink` publishes one JSON array of legacy `update` objects per
`send_interval` to the **local** mosquitto, topic **`messages`**, QoS 1. Delivery to
the pitstop (queueing during LTE loss, persistence) is mosquitto's bridge job; the
repo ships the bridge configuration under `deploy/mosquitto/`. The uplink keeps only
a small in-RAM queue for the case when the local broker itself is down.

## Consequences
- 2 msg/s instead of ~1000 msg/s through mosquitto and LTE; far less MQTT overhead.
- Pitstop telegraf must parse arrays (pitstop team's change in `telemetry-setup`).
- Byte-for-byte equality with the old bridge is no longer a goal; the JSON shape is
  pinned by golden tests in `services/telemetry-uplink/update_test.go`.

## Alternatives
| Alternative | Why not |
|---|---|
| One JSON object per MQTT message | 1000 PUBLISH/PUBACK per second on a constrained link |
| Persistent queue inside the uplink | Duplicates mosquitto bridge persistence |
