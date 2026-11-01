# canbus-viewer — specification

The behavioural source of truth. When code and this file disagree, one of them is a bug: fix the code, or update this file in the same change if the behaviour is meant to change.

canbus-viewer is a developer tool for the EV software stack. It is an independent gRPC client of `services/can-bridge`: it subscribes to every frame the bridge knows and shows them, live, in a filterable tree. It never touches SocketCAN and never decodes or encodes CAN data: every value it shows arrives already decoded in a `can.v1.Frame` from the bridge. Its sister app `tools/canbus-mock` puts frames on the bus; together they test the bridge end to end.

## gRPC stubs

- The client imports `can.v1.can_pb2` and `can.v1.can_pb2_grpc` from `tools/grpc-gen/`, the monorepo's generated Python code (mirrors `services/grpc-gen/` for Go). `scripts/generate.sh` at the repo root creates both; nothing generated is committed.
- `CANBUS_VIEWER_GRPC_GEN=/path` overrides the location.
- Stubs missing or not importable (wrong protobuf/grpcio runtime, partial generation): the app still starts, shows an error dialog naming the cause and the fix (`run scripts/generate.sh from the repo root`), logs it as ERROR and shows `ERR` in the status bar. CONNECT retries loading the stubs, so the user can generate them and connect without restarting.

## DBC

- On start the app locates the repo root and reads `can-db/CAN_DB.dbc`. The path is shown in the toolbar with OPEN… (choose another file) and RELOAD (re-read the current one).
- The DBC is read for exactly three facts per `BO_` line: ID, frame name, sender node. Nothing else in it is used (no signals, no `VAL_`, no cycle times).
- IDs with bit 31 set are extended; the bridge identifies them without that flag (`2566869221` in the DBC is `0x18FF50E5` on the wire and in gRPC). The viewer stores and subscribes with the masked ID.
- Sender `Vector__XXX` (DBC for "no sender") is shown as the group `(no sender)`.
- A line that looks like `BO_` but does not parse is skipped and logged as WARN with its line number; the file loads if at least one frame parses. No frames at all is an error and the previous DBC stays loaded.
- Loading another DBC while connected re-subscribes with the new ID set (the stream is reopened).

## Connection

- The toolbar has a SERVER field (`host:port`, default `localhost:50051`, remembered) and a CONNECT button (Ctrl+Return) that becomes DISCONNECT while a connection is wanted. Enter in SERVER connects, or reconnects to the new address while connected.
- On CONNECT the client opens one `Subscribe` stream and sends one `add` with every DBC ID and no sources (= both RECEIVED and TRANSMITTED). The stream stays open; the viewer never sends `remove`.
- Link states, shown as a lamp in the toolbar and as the readout in the status bar:
  - `OFFLINE`: not connected, by the user's choice.
  - `CONNECTING`: channel being established.
  - `LIVE`: stream open.
  - `RETRY n.ns`: the stream failed; the next attempt is in n.n s.
- On failure (server down, stream ended, bridge shutting down) the client reconnects with exponential backoff: 0.5 s, 1 s, 2 s, 4 s, then 5 s until it succeeds or the user presses DISCONNECT. A successful stream (one that delivered a frame, or stayed open 5 s) resets the backoff; a server that accepts the connection but rejects the subscription keeps backing off. Each failure is logged with its gRPC status code and details.
- Data already received is kept across reconnects and DBC reloads. CLEAR (LATEST panel) empties it.

### Snapshot frames
Right after `add`, the bridge sends the last known frame of each ID with its original timestamp. They are treated as normal frames. After a reconnect the bridge resends frames the viewer already has; an incoming instance identical to the newest one already held for that frame and source (same timestamp, source and raw bytes) is dropped, so reconnects never inflate counts or history.

## Main window

```
┌ toolbar: SERVER [host:port] CONNECT  █ LIVE │ DBC CAN_DB.dbc OPEN… RELOAD │            ⚙ ┐
├ [ FILTER ] text   ─┬─ [ LATEST ]  n / m frames seen     EXPAND ALL  COLLAPSE ALL  CLEAR │
│ [ FRAMES ]         │  NAME              ID        VALUE    UNIT  COUNT   RATE   AGE      │
│ ALL NONE INVERT    │  ▸ Pedals_JTSN…    041                    1,234   100.0  0.01 s   │
│ ☑ BMSMaster        │  ▾ Dashboard_C…    3E1                      812    10.0  0.07 s   │
│   ☑ BMSMaster_NODE │      PRND                   P                                     │
│   …                │      Speed                  42.5     km/h                         │
├ [ LOG ]  info 12   warn 1   err 0                                            OPEN LOG ┤
└ status: █ LIVE   412 fps · 120 331 frames   message                                     ┘
```

### FILTER and FRAMES (left panel)
- **FILTER** text box (Ctrl+F), applied as you type to both the LATEST tree and the FRAMES checklist. Case-insensitive substring match against:
  - the hex ID as displayed (`3E1`, `18FF50E5`; a leading `0x` in the filter is ignored),
  - the frame name,
  - signal names.
- A frame whose ID or name matches shows with all its signals. A frame that matches only through signal names shows with only those signals, expanded; it appears or disappears as its newest instance's signal set changes (multiplexed frames). Clearing the filter restores each frame's own expanded state.
- **FRAMES** checklist: every DBC frame, grouped by sender node, with ALL / NONE / INVERT acting on the currently visible items. An unticked frame is hidden from LATEST; it is still received and recorded. Frames never received yet are dimmed. Frames received but not in the DBC appear under `(not in DBC)`.
- Ticks persist across sessions (by ID), including frames not in the DBC and the stored ticks when the DBC fails to load; new DBC frames start ticked.

### LATEST tree (centre)
- One top-level row per frame ID, appended the first time that ID is received (first-arrival order). The source (RECEIVED/TRANSMITTED) is not shown here: a row shows the newest instance from either source.
- Columns: NAME | ID | VALUE | UNIT | COUNT | RATE | AGE.
  - Frame row: NAME (frame name from gRPC), ID (hex: 3 digits, or 8 for extended), COUNT (instances received), RATE (Hz), AGE (time since the newest instance).
  - Signal sub-row, one per signal of the newest instance, in gRPC order: NAME (signal), VALUE (the `label` when the bridge sent one, else the number), UNIT.
- Numbers are shown with up to 6 significant digits, no trailing zeros, no exponent below 1e9.
- RATE = (k − 1) / (t_k − t_1) over the instances whose bridge timestamps fall in the 5 s before the newest one; `—` when fewer than 2 such instances exist or AGE exceeds 5 s.
- AGE = local wall clock − bridge timestamp of the newest instance, clamped at 0. It assumes the two clocks agree; a frame stamped more than 1 s in the future logs a clock-skew WARN (once per connection).
- Every column is sortable by clicking its header; clicking again reverses; a third click returns to first-arrival order. Sub-rows keep gRPC order.
- Frames start collapsed. A frame's expanded state is remembered across sessions (by ID). EXPAND ALL / COLLAPSE ALL act on visible frames.
- The header shows `n / m frames seen` (n received IDs, m DBC frames).
- Double-clicking a row (or pressing Enter on it) opens the History window of that frame; on a signal row, of its frame.
- CLEAR empties LATEST, all histories and open History windows' contents; the log is not cleared.
- No raw data, no source, no liveness markers in LATEST.
- An empty LATEST says why, in the middle of the table: stubs missing, not connected, waiting for can-bridge, subscribed and waiting for frames, or no received frame matches the filter.

### Refresh
The view refreshes at 10 Hz. Values that change faster are sampled at that rate; every instance is still counted and kept in history.

## History window

- One non-modal window per frame, opened from LATEST; several can be open at once. Opening an already open frame raises its window. Title: `History — <frame name> <hex ID>`.
- Shows the last N instances of that frame (N = history depth, Settings, default 10, range 1–1000), newest at the top.
- Columns: # | TIME | Δt ms | SRC | DLC | RAW | one column per signal.
  - `#`: the instance's sequence number for that frame (1 = first ever received).
  - TIME: bridge timestamp, local time, `HH:MM:SS.mmm`.
  - Δt ms: time since the previous instance of the frame (any source), 3 decimals, also on the oldest row shown when its predecessor has scrolled out of the window; empty only on #1.
  - SRC: `RX` (RECEIVED, from another node) or `TX` (TRANSMITTED by the bridge's device).
  - DLC: raw byte count; RAW: bytes as spaced hex.
  - Signal columns in order of first appearance; header `NAME [unit]`. Values with a label show as `P (0)`, others as numbers.
- A signal cell whose shown value differs from the previous instance (the row below it; for the oldest row shown, the instance just before it, which is no longer listed) is drawn in reverse video.
- Selecting rows shows a mid-tone bar, not reverse video; a selected changed cell keeps its reverse video with dark rules along its top and bottom. The selection stays on the same instances while the view updates.
- Live while open. FREEZE stops updating the view; recording continues; unfreezing jumps to the current history.
- A header line shows frame name, ID, sender node, COUNT and the depth.
- Open History windows (by ID) and their geometry are not restored on restart.

## Log

- The app keeps a log of events that matter to the user: the last 5 000 entries, each with local time, level (`INFO`, `WARN`, `ERROR`), source and message.
- **Strip** (above the status bar, always visible): `[ LOG ]  info N  warn N  err N` and OPEN LOG (Ctrl+L). The warn and err counters show in reverse video (warn/error state) while non-zero.
- **Window** (OPEN LOG): separate, non-modal, live table TIME | LEVEL | SOURCE | MESSAGE, newest last, WARN rows in warn state, ERROR rows in error state. FREEZE, CLEAR (also resets the counters) and a text filter (matches every column, so `WARN` filters by level). Size, position and open/closed state persist.
- What is logged:
  - INFO: gRPC stubs loaded (path); DBC loaded (path, frame count); connecting to / connected to / disconnected from an address; snapshot duplicates dropped after a reconnect (count).
  - WARN: unparsable DBC lines; stream failed (status code + details) and the retry delay; a frame whose ID is not in the DBC (once per ID); a frame whose name differs from the DBC (once per ID); bridge timestamp going backwards for a frame and source (once per ID per connection); clock skew (see AGE).
  - ERROR: gRPC stubs missing or not importable; DBC unreadable or empty; the GUI intake dropping frames because it fell behind (count per drain).
- Transient status messages also appear in the status bar for 6 s (12 s for errors).

## Settings

Cog in the toolbar. Phosphor colour (presets Off-white, P1 green, P3 amber, or custom), CRT glow and scanlines, history depth per frame (1–1000, default 10; applies live, shrinking trims existing histories). Saved on Save.

## Persistence (QSettings `ekoenergia/canbus-viewer`)

Window geometry, server address, DBC path, unticked frame IDs, expanded frame IDs, LATEST sort column, theme, history depth, log window geometry and open state. A session that was connected on exit does not auto-connect on start.

## Look

Identical visual language to canbus-mock: monochrome phosphor on near-black, IBM Plex Mono, `[ SECTION ]` headers, segment buttons, reverse video for warn/error, optional CRT overlay on every window.
