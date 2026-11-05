# Task 03: `perlakit` foundation packages + `go test` in `check.sh`

**Goal:** create the shared library `services/internal/perlakit/` with the packages
every service needs, and make `scripts/check.sh` run vet and tests.
`status` and `grpcserve` come in task 05; services adopt the library in task 07.

**Spec:** `docs/architecture.md` §7.
**Depends on:** 02

## Files
- Create: `services/internal/perlakit/{logging,clock,freshness,sdnotify,atomicfile,bridgeclient}/` each with `*_test.go`.
- Move: `services/can-bridge/internal/logging/logging.go` → `perlakit/logging` (update the import in can-bridge; behaviour unchanged).
- Modify: `scripts/check.sh` — after the build step run `go vet ./...` and `go test ./...` in `services/` (respect `--skip-build`); report failures like the other checks.
- Create: `services/internal/perlakit/README.md` (one paragraph per package, rule: no domain knowledge).

## Interfaces (provided)

| Package | API (names fixed for later tasks) |
|---|---|
| `logging` | `New(level slog.Level) slog.Handler` (journald `<N>` prefixes when `JOURNAL_STREAM` is set, text otherwise); `Setup(levelFlag string) error` sets `slog.Default`; `type Limiter` with `Allow(key string) (ok bool, suppressed int)` (1 per key per 10 s) |
| `clock` | `type Clock interface { Now() time.Time; Mono() int64 }`; `Real()`; `type Manual struct` with `Set(wall time.Time, mono int64)`, `Advance(d time.Duration)` |
| `freshness` | `Of(sourceMonoNs, nowMonoNs int64, staleAfter time.Duration) common.v1.Freshness` — `sourceMonoNs == 0` ⇒ MISSING; age ≤ staleAfter ⇒ FRESH; else STALE. Negative age (clock skew between frames) ⇒ FRESH |
| `sdnotify` | `Ready()`, `Stopping()`, `Status(string)`, `Watchdog(ctx, alive func() bool)` — pings `WATCHDOG=1` every `WATCHDOG_USEC/3` only while `alive()` returned true since the last ping; all no-ops when `NOTIFY_SOCKET` is unset. Raw unixgram datagram, no cgo, no go-systemd dependency |
| `atomicfile` | `Write(path string, data []byte, perm os.FileMode) error` (tmp in same dir, fsync file, rename, fsync dir); `Read(path string) ([]byte, error)`; leftover `*.tmp` from a crash is ignored and removed by the next `Write` |
| `bridgeclient` | `Run(ctx, addr string, req *can.v1.SubscribeRequest, handle func(*can.v1.SubscribeResponse)) error` — subscribe forever, backoff 0.5 s → 10 s ×2, reset after 30 s healthy stream, rate-limited warnings, returns only on `ctx` done. `Options{OnConnect, OnDisconnect func()}` for status counters. Port from `data-logger/client.go` (identical in uplink) |

## Steps
- [x] Write the test tables → fail → implement each package.
- [x] Switch can-bridge to `perlakit/logging`; delete the old package.
- [x] Extend `check.sh`; run it.
- [x] Commit `feat(perlakit): foundation packages; check runs go test`.

## Test cases

`freshness.Of` (staleAfter = 500 ms, now = 10 s):

| source_mono | Expected |
|---|---|
| 0 | MISSING |
| 9.6 s | FRESH |
| 9.5 s (exactly 500 ms) | FRESH |
| 9.4 s | STALE |
| 10.1 s (future) | FRESH |

`sdnotify` (fake socket via `t.TempDir()` + `NOTIFY_SOCKET`, `WATCHDOG_USEC=300000`):

| # | Scenario | Expected datagrams |
|---|---|---|
| 1 | `Ready()` | `READY=1` |
| 2 | `alive` always true, run 350 ms | ≥ 3 × `WATCHDOG=1` |
| 3 | `alive` false after first ping | exactly 1 × `WATCHDOG=1` |
| 4 | `NOTIFY_SOCKET` unset | no error, nothing sent |

`atomicfile`:

| # | Scenario | Expected |
|---|---|---|
| 1 | Write then Read | same bytes, perm as requested |
| 2 | Existing file, Write new content | old content until rename, new after; no `*.tmp` left |
| 3 | Stale `x.tmp` present before Write | removed, Write succeeds |
| 4 | Directory not writable | error returned, original file untouched |

`bridgeclient` (in-process `bufconn` server implementing `CanBridgeService`):

| # | Scenario | Expected |
|---|---|---|
| 1 | Server streams 3 frames | handler called 3 times in order; request sent once on connect |
| 2 | Server closes stream after 1 frame | client reconnects, re-sends request, receives next frames |
| 3 | Server down at start, up after 1 s | connects within backoff, `OnConnect` called once |
| 4 | ctx cancelled | `Run` returns `nil` within 100 ms |

`logging.Limiter`: same key twice within 10 s ⇒ second `Allow` false; after 10 s ⇒ true with `suppressed == 1`.

## Acceptance
- `scripts/check.sh` shows a "go test" line and passes.
- `grep -rn "internal/logging" services/can-bridge` returns nothing.
