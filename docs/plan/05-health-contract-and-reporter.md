# Task 05: health contract, `perlakit/status` reporter, `perlakit/grpcserve`

**Goal:** define how services report health over gRPC (ADR 0007) and provide the two
reusable pieces every server/service needs: the status reporter and a generic
latest-value cache + fan-out broker for streaming servers.

**Spec:** `docs/architecture.md` §5.3, §7; ADR 0002, ADR 0007.
**Depends on:** 03

## Files
- Modify: `proto/perla/health/v1/health.proto` (additive, see below).
- Create: `services/internal/perlakit/status/` (+ tests).
- Create: `services/internal/perlakit/grpcserve/` (+ tests).

## Proto changes (`health.v1`)

```
service HealthService {
  rpc Report(stream ServiceHealth) returns (ReportAck);   // 1 msg/s + on state change
  rpc Watch(WatchRequest) returns (stream SystemHealth);  // latest on connect, then on change + 1/s
}
message ReportAck {}
message WatchRequest {}
```

- `ServiceHealth`: keep fields; remove the stale `// topic …` comments. The `header`
  is filled by the reporter (`service`, `published_*`).
- `Warning`: add `WarningSeverity severity_level = 4` enum
  (`UNSPECIFIED, INFO, DEGRADED, FAILED`) and mark `string severity = 3` deprecated
  (do not delete: buf breaking). `code` stays `uint32`; codes are listed in task 06.
- `ServiceSummary`: add `uint64 last_run_age_s = 5` (periodic jobs).

## `perlakit/status` API

```
type Reporter struct{ … }
func New(service, version string, opts Options) *Reporter    // Options{Addr string (health-monitor), Interval time.Duration (1s), Clock clock.Clock}
func (r *Reporter) Run(ctx context.Context)                   // connect, stream every Interval and on SetState, reconnect forever (backoff 0.5→10 s)
func (r *Reporter) SetState(s health.v1.HealthState, reason string)
func (r *Reporter) Counter(name string) *Counter              // atomic uint64 Add/Load
func (r *Reporter) Gauge(name string) *Gauge                  // atomic float64 Set/Load
func (r *Reporter) Stop(ctx)                                  // send STOPPING, close stream
```

Rules: `SetState`, counters and gauges never block and never fail; if health-monitor
is unreachable the reporter just retries. Initial state `STARTING`. `uptime_s` from the
reporter's start. Version string = `git describe --always --dirty` injected by
`scripts/build.sh` with `-ldflags -X …/perlakit/status.BuildVersion=…` (modify
`build.sh`).

## `perlakit/grpcserve` API

```
type Broker[K comparable, V any] struct{ … }     // latest-value cache + fan-out
func NewBroker[K, V](opts BrokerOptions) *Broker[K, V]   // BrokerOptions{Buffer int, Cached func(K) bool}
func (b *Broker) Publish(key K, v V)                     // non-blocking
func (b *Broker) Subscribe(keys []K) (<-chan V, func())  // empty keys = all; sends cached values of keys first
func Serve(ctx, lis net.Listener, register func(*grpc.Server)) error  // graceful stop on ctx done
```

Overflow per subscriber: for cached keys, coalesce (only the newest value per key is
kept); for non-cached keys (events), drop and count. `Dropped()` exposes the counter.
Model it on `services/can-bridge/server/broker.go` (cache and delivery under one mutex
so a cached value always precedes a newer live one of the same key).

## Steps
- [ ] Proto change; `scripts/generate.sh`; `buf breaking` passes.
- [ ] Tests (tables) → fail → implement `status` (against a `bufconn` fake HealthService) and `grpcserve`.
- [ ] Commit `feat(perlakit): health reporter and streaming broker`.

## Test cases — `status`

| # | Scenario | Expected at fake server |
|---|---|---|
| 1 | Run, wait 2.5 s (manual ticker or short Interval in test) | ≥ 2 messages, `state=STARTING`, `service`/`version` set |
| 2 | `SetState(OK, "")` | a message arrives immediately (not waiting for the tick) |
| 3 | `Counter("frames_in").Add(5)` | next message has `counters["frames_in"]==5` |
| 4 | Server down for 2 s then up | reporter reconnects and resumes; `SetState` during outage did not block (measure < 1 ms) |
| 5 | `Stop` | last message `state=STOPPING`, stream closed |

## Test cases — `grpcserve.Broker`

| # | Scenario | Expected |
|---|---|---|
| 1 | Publish A=1, B=2; Subscribe([A]) | receives 1 only |
| 2 | Subscribe([]) after A=1, B=2 | receives both cached values, then live |
| 3 | Buffer=2, slow subscriber, Publish A=1..10 (cached key) | after draining: last value received for A is 10; no block in Publish |
| 4 | Non-cached key E, Buffer=1, publish 3 events without reading | 1 received, `Dropped()==2` |
| 5 | Publish while Subscribe snapshot in progress (race test with `-race`) | cached value of a key never arrives after a newer live value of the same key |
