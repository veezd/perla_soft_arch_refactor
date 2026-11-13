# telemetry-uplink

Background service that subscribes to **every** frame published by `services/can-bridge` over gRPC and, every `send_interval`, publishes them as one JSON batch to the **local** mosquitto broker. From there mosquitto forwards them to the pitstop (bridge config: [`deploy/mosquitto/`](../../deploy/mosquitto/perla-bridge.conf), installed by `scripts/mosquitto.sh`). Decision record: [ADR 0004](../../docs/adr/0004-pitstop-json-batches-on-messages.md).

MQTT is used only here (ADR 0002). The uplink never talks to the pitstop directly.

## Output

One MQTT message per `send_interval` (default 500 ms) on topic **`messages`**, QoS 1, not retained. The payload is a JSON **array** of legacy `update` objects, one per received frame:

```json
[{"type":"update","message_name":"BMSMaster_JK_Pack",
  "entry":{"signals":[{"name":"BMSMaster_JK_PackVoltage","value":98.4,"unit":"V"}],
           "timestamp":"2026-01-12T14:23:45.123456789+01:00"}}, ...]
```

- Every frame of the interval is sent (no downsampling, no size cap). An empty interval publishes nothing.
- `timestamp` is the time can-bridge received the frame, RFC 3339 with nanoseconds and the local offset.
- Signals carry only `name`, `value`, `unit`. `Signal.label` and raw frame bytes are not sent. Non-finite values (NaN, Inf) are skipped, as JSON cannot hold them.
- The field names and their order are pinned by the golden test in `update_test.go`. Do not change them without changing the pitstop.

At ~800 frames/s that is about 2 MQTT messages/s of ~100 kB instead of ~800 messages/s.

## Buffering and failure modes

Delivery to the pitstop (queueing while the LTE link is down) is **mosquitto's** job: the bridge uses QoS 1, `cleansession false`, `max_queued_messages 2000` (about 1000 s of batches) and persistence. The uplink only has to hand batches to the local broker, which is on the same machine.

| Failure | What happens |
|---------|--------------|
| Local mosquitto down or restarting | Batches wait in an in-RAM queue of `buffer_batches` (default 60 = 30 s). paho reconnects in the background (2 s, up to 10 s). Delivery continues in order after the broker is back. |
| Outage longer than `buffer_batches × send_interval` | The **oldest** batch is dropped when the queue is full, so the pitstop gets the freshest data. Each drop is counted in `batches_dropped`, a warning is logged on the first drop and then every 120, and the service is `DEGRADED` for 60 s after the last drop. |
| No PUBACK within 10 s, or the connection breaks mid-publish | The batch stays at the head of the queue and is sent again, so delivery is at-least-once: the pitstop may see a batch twice. |
| LTE / pitstop link down | Not visible to the uplink. mosquitto queues on the bridge (see below). |
| can-bridge down or restarting | The uplink keeps reconnecting with backoff (0.5 s → 10 s) and resubscribes. State is `DEGRADED` meanwhile. |
| Uplink slower than the bridge | A buffer of 4096 frames sits between gRPC and the main loop. When it is full, the gRPC receive waits, and can-bridge drops frames for the slow subscriber (its `dropped_slow_subscriber`). |
| Clean stop (`SIGTERM`) | Frames already received are batched and sent, waiting up to 5 s for the broker. Anything still unsent is logged as a warning. |
| Invalid configuration | Exit code 2 (systemd restarts, the journal shows the reason), nothing is connected. |

After a reconnect, can-bridge first resends the last known frame of every ID with its original timestamp, so the first batch after a restart contains one older copy of each frame.

### Health

Reports to health-monitor (`perlakit/status`) as `telemetry-uplink`:

| State | When |
|-------|------|
| `OK` | can-bridge subscription and local MQTT connection are up, no batch dropped in the last 60 s |
| `DEGRADED` | can-bridge or MQTT disconnected, or a batch was dropped in the last 60 s |
| `FAILED` | startup error that ends the process |

Counters and gauges: `frames_in`, `batches_published` (every `Publish` call, retries included), `batches_acked` (PUBACKs), `batches_dropped`, `queue_batches`.

## Mosquitto bridge to the pitstop

The bridge is configured by [`deploy/mosquitto/perla-bridge.conf`](../../deploy/mosquitto/perla-bridge.conf), a drop-in for `/etc/mosquitto/conf.d/`:

| Setting | Why |
|---------|-----|
| `topic messages out 1` | QoS 1 on the link. With QoS 0 the bridge queues nothing. |
| `cleansession false` | The queue survives a link loss. |
| `max_queued_messages 2000` | The default is 1000. 2000 batches are about 1000 s (~17 min) of 500 ms batches. |
| `max_queued_bytes 200000000` | At most 200 MB of broker RAM for the queue. |
| `persistence true`, `autosave_interval 60`, `persistence_location /var/lib/mosquitto/` | The queue survives a mosquitto restart, at most 60 s of it is lost on a crash. |
| `listener 1883 127.0.0.1` | The local listener of the uplink: loopback only. |

Install it with `scripts/mosquitto.sh install` (needs `mosquitto.pitstop_addr` in `perla.yaml` or `perla.local.yaml`, and sudo). The script never edits `/etc/mosquitto/mosquitto.conf`: it only needs a `include_dir /etc/mosquitto/conf.d` line, which the script reports when it is missing. A directive that `mosquitto.conf` already defines (listener, persistence, queue limits) is not repeated in the drop-in, because mosquitto refuses to start on a duplicate `persistence_location`. `scripts/mosquitto.sh status` shows a diff when the installed drop-in differs from the rendered one, and `scripts/mosquitto.sh render` prints the result without touching anything.

If long backlogs after a link loss are not useful to the pitstop (they flood the link when coverage returns), lower `max_queued_messages`. That is the pitstop team's call and does not change this service.

### Pitstop note

The pitstop telegraf `inputs.mqtt_consumer` subscribes to `messages`, and its starlark processor has to iterate a JSON **array** (one MQTT message = many `update` objects). Until that change is made in the `telemetry-setup` repo, which the pitstop team owns, the pitstop cannot parse these batches. It is not part of this repository.

## Configuration

Settings live in `perla.yaml` under `services.telemetry-uplink` (shared values in `endpoints` and `defaults`, [ADR 0009](../../docs/adr/0009-shared-config-sections.md)) and are filled into the unit on `scripts/services.sh install`. Invalid values make the service exit with code 2.

| Key | Flag | Default |
|-----|------|---------|
| `endpoints.can-bridge` | `-addr` | `localhost:50051` |
| `endpoints.health-monitor` | `-health-addr` | `localhost:50053` |
| `mqtt_host` | `-mqtt-host` | `localhost` |
| `mqtt_port` | `-mqtt-port` | `1883` |
| (not in the unit) | `-client-id` | `perla-telemetry-uplink` |
| `topic` | `-topic` | `messages` (no `+` or `#`) |
| `send_interval` | `-send-interval` | `500ms` (> 0) |
| `buffer_batches` | `-buffer-batches` | `60` (>= 1) |
| `log_level`, else `defaults.log_level` | `-log-level` | `info` (`debug`, `info`, `warn`, `error`) |

The bridge to the pitstop has its own key, `mosquitto.pitstop_addr` (`host:port`), used only by `scripts/mosquitto.sh`.

## Tests

```bash
cd services && go test ./telemetry-uplink/...
go test -tags integration ./telemetry-uplink/...   # also runs the MQTT tests
```

The integration tests (`mqtt_integration_test.go`) start a real `mosquitto -p <free port>` in a temp directory and a fake can-bridge on loopback, and run the real `serve()` against them: one batch of 10 frames on `messages` at QoS 1, delivery in order after a 3 s broker outage, and the oldest batches dropped (counter > 0) in a longer outage. They are skipped when the `mosquitto` binary is missing. `scripts/check.sh` runs them when mosquitto is installed and warns otherwise. They take about 20 s.
