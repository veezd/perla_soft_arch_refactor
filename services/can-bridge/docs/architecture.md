# can-bridge: architecture as built

Snapshot of `main` @ `67e1f87` (2026-11-08). Read this before changing can-bridge.
Refactoring candidates are in [architecture-review.md](architecture-review.md).
Behaviour for operators (flags, health states, failure modes) is in [../README.md](../README.md);
this file covers the code structure and the invariants that the code relies on.

Vocabulary: **module**, **interface**, **seam**, **adapter**, **depth** are used as in the
`codebase-design` skill. An interface is everything a caller must know, not just the Go signature.

## 1. Role and callers

- The only process on the car that touches CAN (ADR 0001). SocketCAN in, DBC decode,
  gRPC `can.v1.CanBridgeService` out: a `Subscribe` stream with a latest-frame cache, and `Transmit`.
- Consumers: `data-logger`, `telemetry-uplink` and `vehicle-state`. All three go through
  `services/internal/perlakit/bridgeclient.Run`. Each one sends **one** `SubscribeRequest` at the start of
  each stream and reconnects with backoff. No client changes its subscription mid-stream today.
  `vehicle-state` sends `remove{}` when it has no IDs (`vehicle-state/shell/service.go:122`).
- `health-monitor` receives can-bridge's health report. Its rules refer to the gauge
  `last_frame_age_ms` by name (`health-monitor/rules.go:36`), and `vehicle-state/core/display`
  mirrors the 1000 ms rule. Metric names are a cross-service contract.

## 2. Module map

| Module | Files | Interface (what callers must know) | Depends on |
|---|---|---|---|
| process wiring | [main.go](../main.go) | flags `-i -addr -health-addr -log-level`; exit 2 on bad log level, exit 1 on fatal error | everything below |
| `monitor` (package `main`) | [monitor.go:21-97](../monitor.go#L21-L97) | `newMonitor(clk, rep, setState)`; push: `onFrame`, `onIdle`, `onDecodeError`; pull: `update(server.Stats)` every 500 ms; `alive()` for the watchdog | `perlakit/{clock,status,sdnotify}`, `server.Stats` |
| `rx` (package `main`) | [monitor.go:99-125](../monitor.go#L99-L125) | `handle(frame, wall, mono, local)`: the callback that `canbus.Receive` calls | `codec`, `server`, `monitor` |
| `canbus.Bus` | [internal/canbus/canbus.go](../internal/canbus/canbus.go) | `Open(ctx, if)`, `Receive(ctx, handle, onIdle)` (blocks; nil on cancel, error on socket failure; `onIdle` at least every 1 s), `Transmit(ctx, frame)` (safe for concurrent use; ctx needs a deadline), `Close` | `golang.org/x/sys/unix`, einride `socketcan` |
| `codec.Codec` | [internal/codec/codec.go](../internal/codec/codec.go) | `New(db)`, `Len`, `IDs` (sorted), `Known(id)`, `Decode(frame, wall, mono)`, `Encode(*can.v1.Frame)`; `ErrUnknownFrame`; read-only after `New` | einride `descriptor`, `grpc-gen/can/v1` |
| `server.CanBridgeServer` | [server/server.go](../server/server.go) | gRPC `Subscribe`/`Transmit`, plus in-process `Publish(frame, source)` (never blocks), `Stats()`, `Shutdown()` (call before `GracefulStop`) | `codec`, `Transmitter` seam, `broker` |
| `server.broker` (private) | [server/broker.go](../server/broker.go) | `add/remove` subscriber, `subscribe(sub, ids, mask)`, `unsubscribe`, `publish`, `stats`, `close` | none (in-process) |

The `Transmitter` seam ([server/server.go:26-28](../server/server.go#L26-L28)) is real: it has
three adapters, `canbus.Bus` (production), `fakeTransmitter` (server tests) and `nopTx` (monitor tests).

Generated dependencies, never committed (`scripts/generate.sh`):
`services/grpc-gen/can/v1` (buf) and `services/internal/candb/gen` (einride cantool from
`can-db/<can_db.main_dbc>`).

```mermaid
flowchart LR
  main[main.go<br/>wiring] --> mon[monitor]
  main --> rx[rx handler]
  main --> bus[canbus.Bus]
  main --> srv[server.CanBridgeServer]
  main --> codec[codec.Codec]
  rx --> codec
  rx --> srv
  rx --> mon
  mon -. polls Stats .-> srv
  srv --> broker[broker]
  srv --> codec
  srv -- Transmitter seam --> bus
  codec --> gen[(candb/gen<br/>generated DBC)]
  mon --> rep[(perlakit/status<br/>Reporter)]
```

## 3. Receive path

```mermaid
sequenceDiagram
  participant K as SocketCAN rx socket
  participant B as canbus.Receive
  participant R as rx.handle (main)
  participant M as monitor
  participant C as codec.Decode
  participant S as server.Publish / broker
  participant G as gRPC subscriber streams
  K->>B: recvmsg (flags) + CLOCK_MONOTONIC
  B->>B: parseFrame (drop error/invalid frames)
  B->>R: frame, wall=time.Now(), mono, local=MSG_DONTROUTE
  R->>M: onFrame (frames_rx++, last frame time, heartbeat)
  alt RTR frame
    R-->>R: return (no signals)
  end
  R->>C: Decode(frame, wall, mono)
  alt unknown ID
    C-->>R: ErrUnknownFrame (silently dropped, not counted)
  else known ID, wrong length/extended flag
    C-->>R: error -> monitor.onDecodeError + warn
  end
  R->>S: Publish(frame, RECEIVED | TRANSMITTED if local)
  S->>S: cache[source][id] = frame (seq++)
  S->>G: non-blocking send per matching subscriber (drop + count when full)
```

Facts that the diagram does not show:

- The bus uses two sockets. The rx socket is a raw `unix.Socket`, because einride `socketcan` does not
  expose `recvmsg` flags. The tx socket is einride `socketcan`
  ([canbus.go:20-31](../internal/canbus/canbus.go#L20-L31)).
- Wall time is `time.Now()` and monotonic time is `unix.ClockGettime`, both taken inside `canbus`.
  Neither goes through `perlakit/clock`, so the receive timestamps cannot be injected.
- The receive metadata (wall, mono, local) is threaded positionally through three interfaces:
  the `canbus.Receive` callback, `rx.handle` and `codec.Decode`.

## 4. Transmit path

`Transmit` → `codec.Encode` → `Bus.Transmit` with a timeout of at most 1 s → `transmitted++`.

- `Encode` rejects, with `InvalidArgument`: a nil frame, an unknown ID, a name that does not match
  the DBC, an unknown or duplicate signal, a non-finite value, a value outside the DBC `[min,max]`
  (where `[0|0]` means no limit), and a value that does not fit the raw field. Values are never
  clamped. Omitted signals take their DBC default.
- A bus write error returns `Unavailable`.
- **Transmit never publishes.** The frame comes back through SocketCAN loopback on the rx socket,
  flagged `MSG_DONTROUTE`, and the receive path publishes it as `FRAME_SOURCE_TRANSMITTED`. The same
  path catches frames from other local processes (for example `cansend`).
- TX safety (allowlist, rate limit) is deferred to plan task 20 H6. There are no TX clients yet.

## 5. Goroutines and lifecycle (`serve`, [main.go:80-137](../main.go#L80-L137))

| Goroutine | Ends when |
|---|---|
| `bus.Receive(ctx, rx.handle, mon.onIdle)` | ctx cancelled (returns nil) or socket error (returns error, cancels the group) |
| `grpcServer.Serve(lis)` | `GracefulStop` |
| `sdnotify.Watchdog(ctx, mon.alive)` | ctx cancelled |
| ticker: `mon.update(bridge.Stats())` every 500 ms | ctx cancelled |
| shutdown: `<-ctx.Done()` → `STOPPING=1` → `bridge.Shutdown()` → `GracefulStop()` | after the stop |
| (in `run`) `status.Reporter.Run` | `repCancel` after `rep.Stop` |

- **Startup order:** open bus → listen → build codec and server → `mon.update` (state OK from start)
  → `READY=1` → start the errgroup.
- **Fatal error:** `run` sets `FAILED`, sleeps 300 ms so that the reporter can flush, and exits 1.
  systemd restarts it after 1 s, forever (`StartLimitIntervalSec=0`).
- **Clean stop:** `rep.Stop` (sends `STOPPING`) with a 2 s timeout.
- `perlakit/grpcserve.Serve` (graceful stop with a hard-stop fallback) is **not** used here: can-bridge
  must end its streams through `bridge.Shutdown()` before `GracefulStop`.

## 6. Invariants (do not break)

1. **Cache before live.** Cache writes, subscription tables and channel sends all happen under
   `broker.mu` ([broker.go:80-81](../server/broker.go#L80-L81)). As a result, a snapshot frame always
   reaches the client before a newer live frame of the same ID.
2. **Publish never blocks.** When a subscriber's queue is full, frames for that subscriber are dropped
   and counted (`dropped_slow_subscriber`; a warning on the 1st drop and every 1000th). Other
   subscribers are unaffected. The per-subscriber queue is 256 + the number of DBC messages, so one full
   snapshot plus live traffic fits ([broker.go:13](../server/broker.go#L13),
   [broker.go:98-106](../server/broker.go#L98-L106)).
3. **Published frames are shared** by the cache and all subscribers. Never mutate a
   `*canGrpc.Frame` or `SubscribeResponse` after `Publish`.
4. **One snapshot frame per ID:** the freshest across the selected sources, by publish sequence
   ([broker.go:161-174](../server/broker.go#L161-L174)). Re-sending `add` for the same ID overwrites
   its sources and sends the snapshot again.
5. **The cache never expires.** Consumers judge age from `timestamp` / `received_mono_ns`.
6. **Empty `ids` in `add` expands to `codec.IDs()`** (every DBC message ID) at the moment of the
   `add`. It is not a wildcard. This is fine because the DBC is fixed per process.
7. **`Codec` is read-only after `New`,** so it is safe from any goroutine.
8. **The watchdog is alive only if the receive loop made progress** (a frame or a 1 s idle tick) since
   the last ping. A silent bus does not count as a stuck loop.
9. **The `DEGRADED` reason is a constant string** ([monitor.go:25-27](../monitor.go#L25-L27)), so that
   the reporter does not resend on every tick. A silent bus is never `FAILED`.
10. **Unknown IDs are normal:** they are not counted and not logged. A known ID with the wrong
    length or extended flag is a decode error (`decode_errors++`, with a warning). RTR frames count in
    `frames_rx` and are never decoded.
11. **`can.v1` is frozen except for additive changes** (`docs/architecture.md` §5.1). That includes
    per-stream `add`/`remove` at any time, even though no client uses it mid-stream today.
12. **Metric names are a contract** (`frames_rx`, `frames_tx`, `decode_errors`,
    `dropped_slow_subscriber`, `subscribers`, `last_frame_age_ms`). `last_frame_age_ms` has 500 ms
    resolution (the monitor tick).

## 7. Tests

| File | Covers | Needs |
|---|---|---|
| [internal/canbus/canbus_test.go](../internal/canbus/canbus_test.go) | `parseFrame` table; monotonic receive time; idle tick on a silent bus; cancelling is never an error (200 iterations) | `vcan0` for 3 of 4 tests (skipped without it) |
| [internal/codec/codec_test.go](../internal/codec/codec_test.go) | Encode matches cantool setters; extended frames; round trip; rejections; sorted IDs; unknown ID; mono passthrough; signal-less `*_NODE` | generated `candb/gen` |
| [server/server_test.go](../server/server_test.go) | fan-out and filtering; Transmit; Shutdown → `Unavailable`; snapshot; freshest across sources; source filter; empty = all; remove; Stats; drop counting | `bufconn`, generated code |
| [monitor_test.go](../monitor_test.go) | OK→DEGRADED at 3 s; stable reason; frame restores OK; Stats → counters; watchdog liveness; rx counts | generated code |

Run them:

```bash
scripts/sync.sh          # fills can-db/ (empty in a fresh checkout)
scripts/generate.sh      # grpc-gen + candb/gen
scripts/can.sh up vcan0  # optional, enables the canbus Receive tests
cd services && go test -race ./can-bridge/...
```

Known gaps:

- No test checks that a frame received with `local=true` reaches subscribers as `TRANSMITTED`.
  The `rx` test checks only counters ([monitor_test.go:148-168](../monitor_test.go#L148-L168)).
- The receive → decode → publish path is never exercised end to end without `vcan0`.
- `run`/`serve` have no tests: `READY` ordering, `FAILED` on a fatal error, and shutdown ordering
  are all untested.
- `waitSubscribers` reads broker internals under `broker.mu` and polls with sleeps
  ([server_test.go:91-112](../server/server_test.go#L91-L112)), because `add` is processed
  asynchronously behind the stream.

## 8. Conventions and constraints

- Code comments are in Polish without diacritics. Docs and log messages are in English.
- Configuration is flags only, rendered from `perla.yaml` into the unit (ADR 0008). Defaults equal the
  documented values.
- Deployment is the `can-bridge.service` template → `perla-can-bridge.service`, `Type=notify`,
  `WatchdogSec=5`, `Nice=-10`, `CPUWeight=1000`, unprivileged (ADR 0006).
- `perlakit` must not contain domain knowledge such as frame or signal names
  (`docs/architecture.md` §7). `grpcserve.Broker` is scoped to vehicle-state and health-monitor.
- Decisions not to re-litigate: ADR 0001 (Go bridge, raw SocketCAN, no WebSocket or gateway),
  0002 (gRPC only, latest-value cache), 0006, 0007 (health via `perlakit/status`), 0008.
