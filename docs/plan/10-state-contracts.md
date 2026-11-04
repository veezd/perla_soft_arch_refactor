# Task 10: `state.v1` service and cleanup of the domain protos

**Goal:** define the `vehicle-state` gRPC contract and bring the never-used domain
protos (`common`, `vehicle`, `battery`, `faults`, `display`) in line with the current
DBC and design, before anything depends on them.

**Spec:** `docs/architecture.md` §5, §5.2, §6.
**Depends on:** 05

## One-time breaking-change exception
These protos have no producers or consumers yet (verified: nothing imports them). This
task may rename/renumber freely **in a single commit**, running
`scripts/check.sh --skip-breaking` for that commit only, and must say so in the commit
message. From the next commit on, rule G5 applies.

## Files
- Create: `proto/perla/state/v1/state.proto`.
- Modify: `proto/perla/{common,vehicle,battery,faults,display}/v1/*.proto`.

## Changes

| File | Change |
|---|---|
| `common.v1.Header` | Keep fields 1–6. Comments (English): `service` = producer; `seq` = per (producer, kind) counter from 1 at process start; `published_*` = publish time; `source_unix_ns` = `Frame.timestamp` of the newest CAN frame the value was computed from; `source_mono_ns` = that frame's `received_mono_ns`. Fix the "can-gateaway" typo. Remove topic comments everywhere |
| `vehicle.v1` | No field changes. Enum mapping comments reference DBC `VAL_ 993 PRND` and `VAL_ 994` |
| `battery.v1.StaleReason` | Rename `STALE_REASON_STALE_RSN_UNSPECIFIED` → `STALE_REASON_UNSPECIFIED` |
| `battery.v1.BatteryPack` | Add `optional double soh_pct = 9` (`BMSMaster_JK_SOH`) |
| `battery.v1.EnergyWindow` | Keep fields (they mirror `rpi_utilities` `EnergyMessage`); drop the "to rewrite" comment; document units and that values are unrounded |
| `faults.v1.Fault` | Add `uint32 severity = 9` (`Severity` signal, 0 if absent), `bool node_halted = 10` (`Node_Execution_Halted`), `bool name_known = 11` (name came from `errors.csv`) |
| `display.v1.DisplayState` | Add `common.v1.Freshness gear_freshness = 10`. `SystemView.warnings` stays `repeated string` (ready-to-show Polish texts) |
| `state.v1` (new) | As below |

```
syntax = "proto3";
package state.v1;
service VehicleStateService {
  // Server-streaming. Sends the latest cached value of every requested state kind
  // first, then live updates. FAULT_EVENT is an event stream (no cache).
  rpc Subscribe(SubscribeRequest) returns (stream StateUpdate);
}
message SubscribeRequest { repeated Kind kinds = 1; } // empty = all
enum Kind {
  KIND_UNSPECIFIED = 0; KIND_SPEED = 1; KIND_ODOMETER = 2; KIND_BATTERY = 3;
  KIND_ENERGY = 4; KIND_FAULTS_ACTIVE = 5; KIND_FAULT_EVENT = 6;
  KIND_VEHICLE_STATUS = 7; KIND_DISPLAY = 8;
}
message StateUpdate {
  oneof value {
    vehicle.v1.Speed speed = 1; vehicle.v1.Odometer odometer = 2;
    battery.v1.BatteryPack battery = 3; battery.v1.EnergyWindow energy = 4;
    faults.v1.ActiveFaults faults_active = 5; faults.v1.FaultEvent fault_event = 6;
    vehicle.v1.VehicleStatus vehicle_status = 7; display.v1.DisplayState display = 8;
  }
}
```

## Steps
- [ ] Edit protos; `buf lint` clean; `scripts/generate.sh`; build passes.
- [ ] Commit `feat(proto): state.v1 service; align domain protos with DBC (one-time breaking cleanup)`.

## Acceptance
- `buf lint` passes with STANDARD; Python stubs generate (`tools/grpc-gen/state/v1/…`).
