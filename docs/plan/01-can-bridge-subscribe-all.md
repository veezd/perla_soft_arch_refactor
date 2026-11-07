# Task 01: can-bridge — empty `ids` subscribes to every DBC frame

**Goal:** `SubscribeRequest.add` with an empty `ids` list subscribes the client to every
message ID in the DBC. Today `server.handleRequests` → `broker.subscribe` iterates zero
IDs, so `data-logger` and `telemetry-uplink` (both send `Add{Subscription{}}`, see
`services/data-logger/client.go:72`, `services/telemetry-uplink/client.go:71`) receive
**nothing**. This is the most urgent defect in the repo.

**Spec:** `docs/architecture.md` §5.1.
**Depends on:** —

## Files
- Modify: `services/can-bridge/internal/codec/codec.go` — add `IDs() []uint32` (sorted list of DBC message IDs).
- Modify: `services/can-bridge/server/server.go` — in the `Add` case, when `len(ids) == 0` use `codec.IDs()`.
- Modify: `proto/perla/can/v1/can.proto` — comment on `Subscription.ids`: "empty = all DBC message IDs".
- Modify: `services/can-bridge/server/server_test.go`, `services/can-bridge/internal/codec/codec_test.go`.

## Interfaces
- Provides: `(*codec.Codec).IDs() []uint32`, ascending, no duplicates, length = `Len()`.
- Semantics: an empty `add` behaves exactly like an `add` listing every DBC ID with the
  given `sources` (cache snapshot of every known ID is sent immediately). `remove` with
  an empty list stays a no-op.

## Steps
- [x] Write the tests below; run `go test ./can-bridge/...` from `services/`; confirm the new ones fail.
- [x] Implement.
- [x] Run tests, then `scripts/check.sh`.
- [x] Commit `fix(can-bridge): empty subscription means all DBC frames` (merged as a035e81 "fix canbridge: empty subscription = every frame").

## Test cases

| # | Setup | Action | Expected |
|---|---|---|---|
| 1 | codec over a test DB with IDs {0x10, 0x20, 0x30} | `IDs()` | `[0x10, 0x20, 0x30]` |
| 2 | server, frames 0x10 and 0x20 already published (cached) | client sends `add{ids: []}` | client receives both cached frames, then a newly published 0x30 frame |
| 3 | as 2 with `sources: [RECEIVED]` | publish 0x10 as TRANSMITTED | client does **not** receive it |
| 4 | client subscribed to all | `remove{ids: [0x20]}`, publish 0x20 and 0x10 | only 0x10 arrives |
| 5 | client subscribed to all | `remove{ids: []}` | still receives everything |

Use the existing test helpers in `server_test.go` (fake transmitter, in-process server).

## Acceptance
- With `scripts/can.sh up`, `build/can-bridge -i vcan0` and `build/data-logger -dir /tmp/x`,
  `cansend vcan0 <some DBC id>#...` produces rows in `/tmp/x/signals/*.part`.
