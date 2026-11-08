# can-bridge: architecture as built

Snapshot of branch `code-review/can-bridge` (2026-11-08). Read this before changing can-bridge.
The review that led to this layout is [architecture-review.md](architecture-review.md).
Behaviour for operators (flags, health states, metrics, failure modes) is in [../README.md](../README.md);
this file covers the code structure and the invariants that the code relies on.

Vocabulary: **module**, **interface**, **seam**, **adapter**, **depth** are used as in the
`codebase-design` skill. An interface is everything a caller must know, not just the Go signature.

## 1. Role and callers

- The only process on the car that touches CAN (ADR 0001). SocketCAN in, DBC decode,
  gRPC `can.v1.CanBridgeService` out: a `Subscribe` stream with a latest-frame cache, and `Transmit`.
- Consumers: `data-logger`, `telemetry-uplink` and `vehicle-state`. All three go through
  `services/internal/perlakit/bridgeclient.Run`. Each one sends **one** `SubscribeRequest` at the start of
  each stream and reconnects with backoff. `vehicle-state` sends `remove{}` when it has no IDs.
- `health-monitor` receives can-bridge's health report and refers to the gauge `last_frame_age_ms` by
  name. Metric names are a cross-service contract.

## 2. Module map

| Module | Files | Interface (what callers must know) |
|---|---|---|
| process wiring | [main.go](../main.go), [config.go](../config.go) | Flags `-i -addr -health-addr -log-level`. Invalid value → exit 2 (`-i` is checked for syntax only; any adapter name is allowed). Fatal runtime error → exit 1. A non-loopback `-addr` only logs a warning. gRPC requests are capped at 64 KiB. `serve` opens the adapters, and `serveOn(ctx, Bus, Listener, clk, rep)` runs the service (tested with `bridgetest` + bufconn). |
| health | [health.go](../health.go) | `evaluate(bridge.Stats, nowMono) verdict` (pure). `healthSink.apply(stats, now)` writes into `perlakit/status` (gauges set, counters += delta of the totals). |
| **`bridge.Bridge`** (deep) | [internal/bridge/bridge.go](../internal/bridge/bridge.go), [broker.go](../internal/bridge/broker.go) | `New(codec, Bus, Options)`; `Run(ctx)` (nil on cancel, bus error otherwise); `Transmit(ctx, *Frame) (can.Frame, error)` (encode errors match `ErrInvalidFrame`); `Subscribe(peer) *Subscription` (`Add`, `Remove`, `Frames`, `Dropped`, `Close`); `Shutdown`/`Done`; `Stats()` (cumulative); `Alive()` (watchdog). |
| `bridge.Bus` (seam) | [internal/bridge/bridge.go](../internal/bridge/bridge.go) | `Receive(ctx, func(canbus.Received), onIdle)`, `Transmit(ctx, can.Frame)` (must respect the ctx deadline; the frame comes back through `Receive` as `Local`), `KernelDropped()`. |
| `canbus.Bus` (production adapter) | [internal/canbus/canbus.go](../internal/canbus/canbus.go) | `Open(ctx, if)`. Separate rx socket (raw `unix.Socket`, `recvmsg` flags, `SO_RXQ_OVFL`) and tx socket (einride `socketcan`). `Received{Frame, Wall, MonoNs, Local}`, with both times taken right after `recvmsg`. |
| `bridgetest.Bus` (test adapter) | [internal/bridge/bridgetest/bus.go](../internal/bridge/bridgetest/bus.go) | In memory. `Inject` (blocks until handled), `Idle`, `Transmitted`, `SetTransmitError`, `BlockTransmit`, `SetKernelDropped`. Loops transmitted frames back as `Local`, like SocketCAN. |
| `codec.Codec` | [internal/codec/codec.go](../internal/codec/codec.go) | `New(db)`, `IDs` (sorted), `Decode(frame, wall, mono)`, `Encode(*can.v1.Frame)`, `ErrUnknownFrame`. Read-only after `New`. |
| `server.CanBridgeServer` (gRPC adapter) | [server/server.go](../server/server.go) | `NewServer(*bridge.Bridge)`. Stream loop, request mapping, status codes (`ErrInvalidFrame` → `InvalidArgument`, other `Transmit` errors and shutdown → `Unavailable`), client logs. |

Generated dependencies, never committed (`scripts/generate.sh`): `services/grpc-gen/can/v1` (buf) and
`services/internal/candb/gen` (einride cantool from `can-db/<can_db.main_dbc>`).

```mermaid
flowchart LR
  main[main.go<br/>wiring · config] --> health[health.go]
  main --> srv[server<br/>gRPC adapter]
  main --> BR
  subgraph BR[bridge.Bridge]
    direction LR
    rules[frame rules · counts · heartbeat] --> broker[broker<br/>cache · fan-out · subscription rules]
  end
  srv --> BR
  health -. Stats .-> BR
  BR --> codec[codec]
  SC[canbus.Bus<br/>SocketCAN] -. Bus seam .-> BR
  MEM[bridgetest.Bus<br/>in memory] -. Bus seam .-> BR
  style BR fill:#0f172a,color:#f8fafc
```

## 3. Receive path (`Bridge.handle`)

1. `canbus.Receive`: `recvmsg` → `CLOCK_MONOTONIC` and wall time → `parseFrame` (drops error and
   invalid frames). When the kernel reported drops, the `SO_RXQ_OVFL` cmsg is read in place with no
   allocation → `KernelDropped`. From the first drop on, the kernel attaches it to every message.
2. `FramesRx++`, `LastFrameMono = Clock.Mono()`, heartbeat.
3. An RTR frame stops here.
4. `codec.Decode`:
   - an unknown ID stops here, silently and without being counted;
   - any other decode error increments `DecodeErrors` and logs at most one warning per frame ID
     per 10 s (`perlakit/logging.Limiter`).
5. Publish with `TRANSMITTED` when `Local`, `RECEIVED` otherwise. The broker caches the frame per
   (ID, source) and does a non-blocking send to each matching subscriber. Drops are counted and
   logged *after* `broker.mu` is released.

## 4. Transmit path (`Bridge.Transmit`)

`codec.Encode` → `Bus.Transmit` with a timeout of at most `Options.TransmitTimeout` (1 s) → `Transmitted++`.

- `Encode` rejects, with an error matching `ErrInvalidFrame` (the message is the codec's text): a nil
  frame, an unknown ID, a name mismatch, an unknown or duplicate signal, a non-finite value, a value
  outside the DBC `[min,max]` (`[0|0]` = no limit), and a value that does not fit the raw field.
  Values are never clamped. Omitted signals take their DBC default.
- **Transmit never publishes.** The frame comes back through the bus loopback as `Local` and is
  published as `TRANSMITTED`. On real SocketCAN this also catches other local writers such as `cansend`.
- TX safety (allowlist, rate limit) is deferred to plan task 20 H6.

## 5. Goroutines and lifecycle (`serveOn`, [main.go](../main.go))

| Goroutine | Ends when |
|---|---|
| `br.Run(ctx)` | ctx cancelled (nil) or bus error (error, cancels the group) |
| `grpcServer.Serve(lis)` | `GracefulStop` |
| `sdnotify.Watchdog(ctx, br.Alive)` | ctx cancelled |
| ticker: `health.apply(br.Stats(), clk.Mono())` every 500 ms | ctx cancelled |
| shutdown: `<-ctx.Done()` → `STOPPING=1` → `br.Shutdown()` → `stopGRPC` (`GracefulStop`, then `Stop` after `shutdownGrace` = 2 s) | after the stop |
| (in `run`) `status.Reporter.Run` | `repCancel` after `rep.Stop` |
| per stream: `server.handleRequests` | the stream ends (`Add` after `Close` is a no-op) |

- **Startup:** validate flags → open bus → listen → `bridge.New` → `health.apply` (OK from start)
  → `READY=1` → start the errgroup.
- **Stop:** after `g.Wait()` there is one last `health.apply`, so the STOPPING/FAILED report has the
  final counts. A client blocked on HTTP/2 flow control cannot hold the stop for more than `shutdownGrace`.
- **Fatal error:** `FAILED`, then a 300 ms flush, then exit 1. systemd restarts it forever.
- **Clean stop:** `rep.Stop` with a 2 s timeout.

## 6. Invariants (do not break)

1. **Cache before live.** Cache writes, subscription tables and channel sends all happen under
   `broker.mu`, so a snapshot frame always reaches a client before a newer live frame of the same ID.
2. **Nothing blocks under `broker.mu`.** Publish never blocks: a full client queue drops and counts
   (`dropped_slow_subscriber`). Logging happens after the unlock. The per-client queue is
   256 + the number of DBC messages.
3. **Published frames are shared** by the cache and all subscribers. Never mutate a `*canGrpc.Frame`
   or `SubscribeResponse` after publishing.
4. **One snapshot frame per ID:** the freshest across the selected sources, by publish sequence.
   Re-sending `add` overwrites the sources and resends the snapshot. Duplicate IDs in one `add`
   resend it once per occurrence, as before.
5. **The cache never expires.** Consumers judge age from `timestamp` / `received_mono_ns`.
6. **Subscription rules live in the broker:**
   - empty `ids` = every DBC message (`codec.IDs()` at `New`);
   - unknown IDs in `add` are skipped and returned for the warning;
   - unknown IDs in `remove` are filtered before the lock is taken.
7. **`Codec` is read-only after `New`.**
8. **The watchdog is alive only if `Run` made progress** (a frame or an idle tick) since the last check.
9. **The `DEGRADED` reason is constant** (`silentReason`). A silent bus is never `FAILED`.
10. **Unknown IDs are normal** (not counted, not logged). RTR frames count in `frames_rx` and are
    never decoded.
11. **`can.v1` is frozen except for additive changes** (`docs/architecture.md` §5.1).
12. **Metric names are a contract:** `frames_rx`, `frames_tx`, `decode_errors`,
    `dropped_slow_subscriber`, `rx_kernel_dropped`, `subscribers`, `last_frame_age_ms`
    (500 ms resolution).
13. **`Stats` totals never decrease** (dropped counts survive disconnect). `healthSink` relies on this
    to compute deltas.

## 7. Tests

| File | Covers | Needs |
|---|---|---|
| [internal/bridge/bridge_test.go](../internal/bridge/bridge_test.go) | frame rules (RTR, unknown, decode errors, local → `TRANSMITTED`), times passed through, heartbeat, `LastFrameMono`, Transmit (encode, loopback, invalid, bus error, timeout), `Stats`, `Shutdown`, `Add` after `Close` | generated code only |
| [internal/bridge/broker_test.go](../internal/bridge/broker_test.go) | snapshot, freshest across sources, source filter, empty = all, unknown IDs, remove, drop counting, no logging under the lock | none |
| [server/server_test.go](../server/server_test.go) | stream fan-out and remove ordering, snapshot over gRPC, status codes, shutdown → `Unavailable`, stream close releases the subscription | `bufconn` |
| [health_test.go](../health_test.go), [config_test.go](../config_test.go) | `evaluate` table, stable reason, deltas once; flag validation and loopback | none |
| [serve_test.go](../serve_test.go) | `serveOn` wiring: bounded stop with a client that stopped reading; final health report includes the last frames | `bufconn` |
| [internal/codec/codec_test.go](../internal/codec/codec_test.go) | encode vs cantool, round trip, rejections, signal-less `*_NODE`, ≤ 5 allocations per `Decode`, `BenchmarkDecode` | generated code |
| [internal/canbus/canbus_test.go](../internal/canbus/canbus_test.go) | `parseFrame`, `parseDropCount` (0 allocations); the `vcan0` tests for receive times, idle ticks and cancel | `vcan0` for `TestReceive*` (skipped otherwise) |

```bash
scripts/sync.sh && scripts/generate.sh   # can-db/ + generated code
cd services && go test -race ./can-bridge/...
```

Known gaps:
- `run` (`FAILED` on a fatal error) and `READY` ordering have no tests; `serveOn` stop paths do.
- Real kernel overflow (`SO_RXQ_OVFL` > 0) is covered only by the cmsg parser test.

## 8. Conventions and constraints

- Code comments are in Polish without diacritics. Docs and log messages are in English.
- Configuration is flags only (ADR 0008). Deployment is `can-bridge.service` (ADR 0006).
- `perlakit` contains no domain knowledge. `grpcserve.Broker` is not used here (see review candidate 4).
- Decisions not to re-litigate: ADRs 0001, 0002, 0006, 0007, 0008.
