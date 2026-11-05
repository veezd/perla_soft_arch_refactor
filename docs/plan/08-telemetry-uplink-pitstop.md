# Task 08: telemetry-uplink → topic `messages`, mosquitto bridge config, tests

**Goal:** the pitstop receives data again: batches on topic `messages` via the local
mosquitto, whose bridge config (queueing during LTE loss) is versioned in the repo.

**Spec:** `docs/architecture.md` §5.4; ADR 0004; old docs `uslugi/pitstop-uplink.md` §7 (bridge parameters).
**Depends on:** 07

## Files
- Modify: `perla.yaml` `services.telemetry-uplink.topic: messages`; flag default `-topic messages` in `main.go`.
- Create: `services/telemetry-uplink/README.md` (format, flags, buffering, failure modes, pitstop note).
- Create: `deploy/mosquitto/perla-bridge.conf` — drop-in for `/etc/mosquitto/conf.d/`: `listener 1883 127.0.0.1` (only if the current config does not define one — document the check), bridge connection to the pitstop address (placeholder `@PITSTOP_ADDR@`, filled from new `perla.yaml` key `mosquitto.pitstop_addr`), `topic messages out 1`, `cleansession false`, `max_queued_messages 2000` (≈ 1000 s of 500 ms batches), `max_queued_bytes 200000000`, `persistence true`, `autosave_interval 60`, `persistence_location /var/lib/mosquitto/`.
- Create: `scripts/mosquitto.sh install|status` — renders and installs the drop-in, restarts mosquitto. Must **not** overwrite an existing `/etc/mosquitto/mosquitto.conf`; shows a diff if a perla drop-in already differs.
- Create: `services/telemetry-uplink/mqtt_integration_test.go` (build tag `integration`, skipped when `mosquitto` binary is absent): starts `mosquitto -p <free port>` in a temp dir.
- Modify: `scripts/check.sh` — run `go test -tags integration ./telemetry-uplink/...` when `mosquitto` is installed (warn otherwise).
- Modify: root `README.md` Services table.

## Test cases

| # | Scenario | Expected |
|---|---|---|
| 1 | Unit: default topic | `messages` |
| 2 | Integration: fake bridge (bufconn or real can-bridge over vcan not needed) streams 10 frames within one interval | exactly 1 PUBLISH on `messages`, QoS 1, JSON array of 10 `update` objects, field order as in `update_test.go` |
| 3 | Integration: stop mosquitto 3 s, keep frames flowing, restart | all batches produced during the outage (≤ `buffer_batches`) delivered in order after restart |
| 4 | Integration: outage longer than `buffer_batches × send_interval` | oldest dropped, `batches_dropped` counter > 0, newest delivered |
| 5 | Unit: topic with `+` or `#` | validation error, exit 2 |

## Pitstop note (copy into README)
The pitstop telegraf `inputs.mqtt_consumer` subscribes to `messages` and its starlark
processor must iterate a JSON array (one MQTT message = many `update` objects). This
is a change in the `telemetry-setup` repo, owned by the pitstop team.

## Steps
- [ ] Tests → fail → implement; README; mosquitto script.
- [ ] Commit `feat(telemetry-uplink): publish to messages; versioned mosquitto bridge config`.
