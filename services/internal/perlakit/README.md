# perlakit

Shared building blocks for every Perla service (`docs/architecture.md` §7).
Rule: **no domain knowledge** here: no CAN frame or signal names, no vehicle
concepts. Domain rules live in the services. The `status` and `grpcserve`
packages arrive in task 05.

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
  is a no-op outside systemd.
- `atomicfile`: `Write` (tmp in the same directory, fsync, rename, fsync of the
  directory) and `Read`. A stale `<path>.tmp` left by a crash is removed by the
  next `Write`.
- `bridgeclient`: `Run` keeps a subscription to can-bridge alive forever:
  reconnects with backoff 0.5 s to 10 s (x2, reset after a 30 s healthy
  stream), re-sends the request on every connection, rate-limits warnings and
  returns `nil` only when the context is done. `Options` carries
  `OnConnect`/`OnDisconnect` hooks for status counters.
