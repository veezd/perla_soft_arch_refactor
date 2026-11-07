# perlakit

Shared building blocks for every Perla service (`docs/architecture.md` §7).
Rule: **no domain knowledge** here: no CAN frame or signal names, no vehicle
concepts. Domain rules live in the services.

- `logging`: journald-aware `slog` handler (`<N>` priority prefixes when
  `JOURNAL_STREAM` points at stderr, plain text otherwise), `Setup(levelFlag)`
  for the `-log-level` flag, and `Limiter` (1 message per key per 10 s,
  reports how many were suppressed).
- `clock`: `Clock` interface with wall `Now()` and `Mono()` (`CLOCK_MONOTONIC`
  ns, comparable with `can.v1.Frame.received_mono_ns`); `Real()` and the
  test-driven `Manual`.
- `freshness`: `Of(sourceMonoNs, nowMonoNs, staleAfter)` maps a source time to
  `common.v1.Freshness`: 0 means MISSING, age up to `staleAfter` FRESH, older
  STALE; a source newer than `now` counts as FRESH.
- `sdnotify`: `Ready`, `Stopping`, `Status` and a liveness-checked `Watchdog`
  loop over a raw `NOTIFY_SOCKET` datagram (no cgo, no go-systemd). Everything
  is a no-op outside systemd. `Progress` (`Beat` from the main loop, `Alive` as the
  watchdog callback) is the ready-made liveness check: alive when the loop beat since the last ping.
- `atomicfile`: `Write` (tmp in the same directory, fsync, rename, fsync of the
  directory) and `Read`. A stale `<path>.tmp` left by a crash is removed by the
  next `Write`.
- `bridgeclient`: `Run` keeps a subscription to can-bridge alive forever:
  reconnects with backoff 0.5 s to 10 s (x2, reset after a 30 s healthy
  stream), re-sends the request on every connection, rate-limits warnings and
  returns `nil` only when the context is done. `Options` carries
  `OnConnect`/`OnDisconnect` hooks for status counters.
- `status`: health `Reporter` (`New(service, version, Options)`, `Run`, `SetState`,
  `Counter(name).Add/Load`, `Gauge(name).Set/Load`, `Stop`). Client-streams
  `health.v1.ServiceHealth` to health-monitor (`Options.Addr`, default
  `localhost:50053`) every `Interval` (1 s) and immediately on a state change,
  starting in `STARTING`. Reconnects forever (backoff 0.5 s to 10 s, reset after
  a 30 s healthy stream, rate-limited warnings). `SetState`, `Counter` and
  `Gauge` never block or fail, also while health-monitor is down; the latest
  state is what reaches it after reconnecting. An empty `version` falls back to
  `BuildVersion`, set by `scripts/build.sh` (`git describe --always --dirty`).
  `Stop(ctx)` sends `STOPPING`, closes the stream and waits for `Run` to return.
- `grpcserve`: `Serve(ctx, lis, register)` runs a gRPC server and stops it
  gracefully when `ctx` is done (hard stop after 3 s, because Watch/Subscribe
  streams never end on their own). `Broker[K, V]` is a latest-value cache with
  fan-out: `Publish(key, v)` never blocks, `Subscribe(keys)` (empty = all) sends
  cached values first and returns a cancel func that closes the channel.
  `BrokerOptions{Buffer, Cached}`: `Cached(key)` false marks a key as an event
  (no cache). When a subscriber is slow, cached keys coalesce (only the newest
  value per key is kept, nothing counted), events are dropped and counted in
  `Dropped()` (total over all subscribers). A cached value always arrives before
  a newer live one of the same key.

## Who uses what

| Package | Used by |
|---------|---------|
| `status`, `logging` | every service |
| `sdnotify` | every long-running service (not the oneshot data-archiver) |
| `clock` | can-bridge, health-monitor, telemetry-uplink, vehicle-state |
| `bridgeclient` | data-logger, telemetry-uplink, vehicle-state |
| `grpcserve` | health-monitor (`Watch`), vehicle-state (`Subscribe`) |
| `atomicfile` | vehicle-state (`odometer.json`) |
| `freshness` | not imported by any service yet (the vehicle-state cores compute source ages themselves) |

Domain-specific shared code lives next to it, not in it: `services/internal/candb` (generated DBC
package with name lookup) and `services/internal/datafiles` (CSV/Parquet file formats shared by
data-logger and data-archiver).
