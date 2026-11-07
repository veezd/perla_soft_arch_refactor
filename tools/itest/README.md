# itest

Helpers for `scripts/itest.sh`, the full-stack integration test on `vcan0` (plan task 19,
`docs/architecture.md` §11). The shell script starts and kills the services; this package
feeds frames and asserts on the gRPC streams.

```
scripts/generate.sh        # tools/grpc-gen (gRPC stubs) must exist
scripts/itest.sh           # runs everything, see its --help
```

No dependency is needed beyond `uv`: `scripts/itest.sh` runs `uv sync` here.

## Why no python-can / cantools

The generated `can.v1` stubs live in the namespace package `can`. python-can installs a
regular package with the same name that shadows it (same reason as in `tools/canbus-viewer`).
So the environment has only `grpcio` and `protobuf`:

- frames are encoded from the plain-text DBC (`dbc.py`: little-endian, non-multiplexed
  signals; anything else is an error) and written on a raw `socket.AF_CAN` socket
  (`cantx.py`, like `tools/canbus-mock`);
- the feeder refuses any interface that is not `vcan*`, so fake RPM frames can never reach a
  real bus.

## Commands (`uv run itest …` or `.venv/bin/itest …`)

| Command | Purpose |
|---------|---------|
| `feed SPEC… [--hz 10] [--duration S \| --count N] [--iface vcan0]` | Sends every `SPEC` once per tick until the duration, the count or SIGTERM. `SPEC` is `FRAME:signal=value,signal=value` (physical values) or `FRAME:raw=HEX` (for `*_NODE` frames without signals) |
| `feed … --expect-after 'CHECK' --within-ms 400 --state-addr A` | After the last frame, the checks must hold within the limit, measured in the same process from the last send (for "speed goes invalid within 400 ms") |
| `expect --check 'CHECK'… --state-addr A --health-addr B [--timeout 5] [--t0 EPOCH] [--ordered] [--also KIND] [--ready-file F]` | Subscribes to vehicle-state `Subscribe` and health-monitor `Watch` (reconnecting, the service may be restarting) and waits until the checks hold. `--ordered`: check *i* must be satisfied by a message arriving after check *i−1* (for event streams); `--ready-file` is created once the streams delivered their first message, so a caller can start the stimulus after the subscription exists |
| `mqtt --port P --frame SPEC…` | Waits for a publish on `messages` whose JSON array contains an `update` for every frame (stdlib MQTT 3.1.1 client, needs only the `mosquitto` broker) |
| `encode SPEC` | Prints the payload hex, to grep the logger's `raw` CSV |
| `odo FILE [--above KM]` | Prints `total_km` of `odometer.json`, optionally waits until it grows |

Exit codes: 0 passed, 1 assertion failed or timed out (the last message of every kind is
printed with each predicate marked ok/FAIL), 2 usage or configuration error.

### Checks

`kind: predicate and predicate`. Kinds: `speed odometer battery energy faults_active
fault_event vehicle_status display` (vehicle-state) and `health` (`SystemHealth`).
Predicates (`itest/pred.py`):

```
display: speed.speed_kmh ~= 21.99:0.05 and speed.freshness == FRESH
health:  services[vehicle-state].state == OFFLINE and overall == FAILED
display: faults.total_active == 0          faults.top.# == 0
fault_event: type == RAISED and fault.node == MPPT and restored == false
energy:  consumption_kwh_per_km unset
display: system.warnings[*] contains CAN
```

`==  !=  >  >=  <  <=` on numbers, `~= value:tolerance`, `contains` on strings, `set`/`unset`
for optional fields. Enums are written with or without their type prefix (`FRESH`,
`FRESHNESS_FRESH`). `name[key]` selects the element whose `service`/`node` equals `key`,
`name[*]` means any element, `name[2]` an index, `#` is the length.

## Tests

`uv run pytest` (encoder, spec parsing, predicate engine, MQTT payload matching). The predicate
tests are skipped when `tools/grpc-gen` has not been generated.
