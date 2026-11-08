# can-bridge architecture review: deepening candidates

2026-11-08 · `main` @ `67e1f87` · scope: `services/can-bridge/` only.
Method: the `improve-codebase-architecture` skill (Matt Pocock), with vocabulary from `codebase-design`
(**module, interface, implementation, depth, deep, shallow, seam, adapter, leverage, locality**).
The structure and invariants that these candidates refer to are in [architecture.md](architecture.md).

> **Status (2026-11-08):** candidates 1, 2 and 3 are implemented on branch `code-review/can-bridge`
> (`internal/bridge`, `health.go`, broker-owned subscription rules). Candidates 4 and 5 are not
> implemented: 4 by design, 5 waits for H6. The "Before" diagrams describe the code at `67e1f87`;
> the current layout is in [architecture.md](architecture.md).

**This is a survey, not a plan. No interfaces are proposed yet.** Turning a candidate into a design
is the next step: the grilling loop (§ How to act on this).

Legend for the diagrams: a box is a module, a dotted edge is a seam, a red edge is leakage, and a
dark box is a deep module.

**Hot spot.** Commit `3630b87` (plan task 07, adopt perlakit) touched every file at once:
`main.go`, a new `monitor.go`, `canbus`, `server` and `broker`. The wiring between the receive loop,
health and the server is where change keeps landing, so the candidates weight it.

**Domain language used below.** There is no `GLOSSARY.md` yet; create it lazily during grilling.
- **Frame**: a CAN frame decoded against the DBC (`can.v1.Frame`).
- **DBC message**: an ID defined in the DBC.
- **Frame source**: `RECEIVED` (from another node) or `TRANSMITTED` (sent from this host).
- **Snapshot**: the latest cached frame per ID, sent on `add`.
- **Subscriber**: one `Subscribe` stream.
- **Silent bus**: no frames, which is not a fault.
- **Decode error**: a known ID that does not match the DBC. An **unknown frame** is an ID not in the
  DBC, which is normal on the bus.

---

## 1. Deepen frame intake into one bridge module behind a bus seam

`Strong` · `ports & adapters`

**Files**
- `main.go:80-137` (`serve`)
- `monitor.go:99-125` (`rx`)
- `server/server.go:39-59` (`Stats`, `Publish`)
- `internal/canbus/canbus.go:76` (the `Receive` callback interface)
- `internal/codec/codec.go:61` (`Decode(frame, wall, mono)`)

**Before:** one received frame crosses five modules, and the frame rules live in package `main`.

```mermaid
flowchart LR
  K[(SocketCAN)] --> B[canbus.Receive]
  B -- "frame, wall, mono, local" --> R[main.rx]
  R -- "wall, mono" --> C[codec.Decode]
  R -- "local→source" --> S[server.Publish]
  S --> BR[broker]
  R --> M[main.monitor]
  S -. Stats poll .-> M
  linkStyle 1,2,3 stroke:#dc2626,stroke-width:2px
```

**After:** the bridge module owns the frame path from "raw frame + receive metadata" to "frame
delivered to subscribers"; the bus sits behind a seam with two adapters.

```mermaid
flowchart LR
  subgraph BRIDGE[bridge module: intake · decode · classify · publish · counts]
    direction LR
    c[codec] ~~~ r[frame rules] ~~~ b[broker]
  end
  SC[SocketCAN adapter] -. bus seam .-> BRIDGE
  MEM[in-memory adapter<br/>tests] -. bus seam .-> BRIDGE
  BRIDGE --> G[gRPC adapter]
  style BRIDGE fill:#0f172a,color:#f8fafc,stroke:#0f172a,stroke-width:3px
```

**Problem:** the rules that matter (skip RTR, unknown frame vs decode error, local → `TRANSMITTED`)
live in package `main`, and the full path can only be exercised on a real `vcan0`.

**Solution:** one bridge module owns intake, decode, classification, publish and its counts, and
reads the CAN bus through a seam that has a SocketCAN adapter in production and an in-memory adapter
in tests. `main` keeps only flags, adapters and the reporter lifecycle.

**Wins**
- Locality: frame rules in one module
- Tests inject frames, read subscriber streams
- local → `TRANSMITTED` finally tested
- No `vcan0` for path tests
- Receive metadata stops crossing three interfaces
- Two adapters justify the bus seam

**Open questions for grilling**
- What sits behind the bus seam: receive only, or receive and transmit? `Transmitter` already has
  three adapters.
- Do the idle tick and the watchdog heartbeat live inside the bridge module or stay in `main`?
- Does the bridge module own the goroutine group and the shutdown order, or does `main` keep them?
- Do the parallel tests on `vcan0` (canbus) stay as tests of the SocketCAN adapter?

---

## 2. Health as a pure read of one stats snapshot

`Worth exploring` · `in-process`

**Files**
- `monitor.go:21-97`
- `server/server.go:39-49`
- `main.go:97-99`, `main.go:116-127`
- `monitor_test.go`

**Before:** two counting mechanisms feed one reporter.

```mermaid
flowchart LR
  R[rx] -- "push: onFrame / onDecodeError" --> M[monitor<br/>5 entry points]
  S[server.Stats] -. "pull every 500 ms<br/>+ prevTx / prevDropped deltas" .-> M
  M --> REP[(status.Reporter)]
  linkStyle 0 stroke:#dc2626,stroke-width:2px
```

**After:** one snapshot in, one evaluation out.

```mermaid
flowchart LR
  SNAP[cumulative stats snapshot<br/>rx · tx · decode errors · dropped · subscribers · last frame] --> EV[health evaluation<br/>snapshot + now → state, reason, gauges]
  EV --> REP[(status.Reporter)]
  style EV fill:#0f172a,color:#f8fafc,stroke-width:3px
```

**Problem:** `frames_rx` and `decode_errors` are pushed through callbacks, while `frames_tx`,
`dropped_slow_subscriber` and `subscribers` are pulled from `server.Stats` and converted to deltas.
As a result, `monitor` has five entry points and its tests need a real `status.Reporter`.

**Solution:** the frame path keeps every total and the last-frame time in one cumulative snapshot;
health evaluation becomes a function of the snapshot and the current time; one small step writes the
result into the reporter.

**Wins**
- Monitor interface shrinks to one call
- Table tests, no Reporter needed
- Delta bookkeeping in one place
- Folds naturally into candidate 1

**Open questions for grilling**
- `status.Counter` only has `Add` (`perlakit/status/status.go:52`), so somebody converts totals to
  deltas. Does that stay in can-bridge, or does `perlakit/status` grow a "set total"? A change there
  touches every service.
- The heartbeat (`sdnotify.Progress`) is liveness, not health. Keep it separate from the snapshot?

---

## 3. Move subscription rules into the frame cache module and test them there

`Strong` · `in-process`

**Files**
- `server/server.go:98-137` (`handleRequests`)
- `server/broker.go:150-182`
- `server/server_test.go:91-112` (`waitSubscribers`)

**Before:** the rules are split across the seam, and tests reach past the interface.

```mermaid
flowchart LR
  T[server_test] -- "bufconn stream" --> H[gRPC adapter<br/>empty ids = all DBC<br/>drop unknown ids]
  H --> BR[broker<br/>cache · sources · ordering]
  T -. "reads broker.mu, sub.ids<br/>polls with sleep" .-> BR
  linkStyle 2 stroke:#dc2626,stroke-width:2px
```

**After:** the frame cache module owns every subscription rule and is the test surface.

```mermaid
flowchart LR
  T1[cache tests<br/>direct, deterministic] --> FC[frame cache module<br/>empty = all · unknown dropped · snapshot · sources · drops]
  T2[stream tests<br/>bufconn, fewer] --> H[gRPC adapter<br/>Recv/Send loop · EOF · Unavailable · logging]
  H --> FC
  style FC fill:#0f172a,color:#f8fafc,stroke-width:3px
```

**Problem:** "empty `ids` = every DBC message" and "drop unknown IDs" live in the gRPC adapter, while
cache, source and ordering rules live in `broker`. The gRPC tests therefore lock `broker.mu`, read
`sub.ids` and poll with sleeps, because `add` is applied asynchronously behind the stream.

**Solution:** the frame cache module takes the DBC's message set and owns the full subscription
rules. It becomes the test surface for snapshot, source filtering, empty = all, remove and drop
counting. The gRPC adapter keeps only stream mechanics and status codes.

**Wins**
- The interface is the test surface
- Deterministic tests, no polling
- Delete the `waitSubscribers` internals peek
- Locality: subscription semantics in one module
- Faster suite, fewer bufconn tests

**Open questions for grilling**
- How does the cache module learn the DBC message set without importing `codec`?
- Which of the current bufconn tests survive as stream tests? Candidates: fan-out, shutdown, Transmit.
- The `add` and `remove` logging: does it stay in the adapter?

---

## 4. Fold the can-bridge broker into `perlakit/grpcserve.Broker`

`Speculative` · `in-process`

**Files**
- `server/broker.go`
- `services/internal/perlakit/grpcserve/broker.go`

**Before:** two latest-value-cache and fan-out modules use the same ordering trick
(`grpcserve/broker.go:41-43` cites the can-bridge broker as its model).

**After, if merged:** `grpcserve.Broker` would have to gain mutable per-stream keys, a second cache
dimension (frame source, with a freshest-across-sources snapshot) and drop-on-full instead of its
coalescing backlog. That widens its interface for one caller, which makes it shallower, not deeper.

**Problem:** a fix to the cache-before-live ordering would have to land twice.

**Solution:** do not merge. The semantics differ for real reasons:
- `can.v1` is frozen and allows `add`/`remove` at any time.
- The bus carries up to about 4000 frames/s, and `data-logger` wants every frame plus a drop count,
  whereas `grpcserve` coalesces per key.
- `docs/architecture.md` §7 scopes `grpcserve` to vehicle-state and health-monitor.

**Wins**
- Record why two brokers exist
- Future reviews stop re-suggesting it

> **ADR candidate.** "can-bridge keeps its own frame broker; `grpcserve.Broker` serves state
> streams." This is consistent with ADR 0002 and §7. Write it only if the team agrees, so that it is
> not re-litigated.

---

## 5. Give TX policy its own module before H6 lands

`Speculative` · `in-process`

**Files**
- `server/server.go:139-154` (`Transmit`)
- `docs/plan/20-optional-hardening.md` (H6)

**Before:** `Transmit` = encode → transmit with a timeout → map errors to status codes, all inside the
gRPC adapter. H6 (allowlist, per-ID token bucket, `requested_by` in logs) is specified "in can-bridge
`Transmit`", which would put it in the same place.

**After:** TX policy is a module on the existing `Transmitter` seam, and the gRPC handler stays
encode → transmit → map errors.

**Problem:** none today. The friction arrives with H6.

**Solution:** when H6 starts, put the TX safety rules in their own module behind the `Transmitter`
seam instead of in the gRPC handler.

**Wins**
- TX rules testable without gRPC
- Locality for safety rules

YAGNI: there are no TX clients yet (`docs/architecture.md` §10). Revisit when the first one appears.

---

## Top recommendation

**[Candidate 1: deepen frame intake into one bridge module behind a bus seam](#1-deepen-frame-intake-into-one-bridge-module-behind-a-bus-seam).**
The frame path is the critical path of the whole car, it is the recent hot spot, and its rules are the
least tested: nothing checks local → `TRANSMITTED`, and the full path needs `vcan0`. Candidate 2 folds
into it. Candidate 3 is independent and cheap, and can go first or in parallel as a quick win.

## How to act on this (for agents)

1. **Pick one candidate and run the grilling loop.** Use the `grilling` skill, then `codebase-design`
   (DESIGN-IT-TWICE) for alternative interfaces. Decide the seam placement, what sits behind it and
   which tests survive *before* writing code.
2. **Keep the domain model current.** When a new module is named after a domain concept, add the term
   to `GLOSSARY.md` (create it lazily, at the repo root or under `services/can-bridge/`). When a
   candidate is rejected for a load-bearing reason, record an ADR in `docs/adr/` (next number: 0009).
3. **Hard constraints:**
   - The `can.v1` wire behaviour is frozen (additive changes only).
   - Metric names are a contract with health-monitor and vehicle-state.
   - Flags and defaults follow ADR 0008.
   - `perlakit` gets no domain knowledge.
   - Invariants 1–12 in [architecture.md §6](architecture.md#6-invariants-do-not-break) hold.
4. **Testing rule: replace, don't layer.** New tests go at the deepened module's interface; delete
   the shallow tests that it makes redundant. Verify with
   `cd services && go test -race ./can-bridge/...` (prerequisites in
   [architecture.md §7](architecture.md#7-tests)), plus `scripts/check.sh`.
