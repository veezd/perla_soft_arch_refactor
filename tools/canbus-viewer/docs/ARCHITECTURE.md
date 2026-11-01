# canbus-viewer — architecture

How the code is organised and why. Behaviour lives in [SPEC.md](SPEC.md); this file covers structure, threading and invariants.

## Layers

```
src/canbus_viewer/
  core/        pure Python domain: no Qt imports, fully unit-tested
  gui/         PySide6 windows, models, theme; thin glue over core
  app.py       entry point (`canbus-viewer` script)
```

`core` imports from `grpc` (only `client.py`) and the standard library. `gui` may import `core`; `core` never imports `gui` or `PySide6`. This boundary keeps the logic testable without a display, so guard it in review.

### core modules

| Module | Owns |
|---|---|
| `dbc.py` | Plain-text read of `BO_` lines → `Dbc` of `DbcFrame(frame_id, name, sender, extended)`; ID masking; `find_repo_dbc`. |
| `frames.py` | `Signal` and `FrameInstance`, the immutable value types everything else passes around; `Source` (`RX`/`TX`). |
| `stubs.py` | Locating `tools/grpc-gen` and importing `can.v1.can_pb2` / `can_pb2_grpc`; turns every failure into a `StubsError` with a user-facing fix. |
| `client.py` | `BridgeClient`: the stream thread, reconnect loop, proto → `FrameInstance` conversion, bounded intake queue, link-state events. |
| `backoff.py` | `Backoff`: the retry delay sequence. |
| `store.py` | `FrameStore`: per-frame state (latest instance, count, ring of the last N instances, rate window), first-arrival order, snapshot dedupe, anomaly detection (timestamps going backwards, unknown IDs, name mismatch) reported as log entries. |
| `filtering.py` | `FrameFilter`: the FILTER text + unticked IDs → which frames and which signals are visible. |
| `formatting.py` | Every string the UI shows for an ID, value, rate, age, timestamp, raw bytes. |
| `log.py` | `LogBook`: thread-safe capped log with per-level counters, a drain cursor for the GUI, and `once(key)` for warnings that must not repeat. |

`devserver.py` (outside core) is a fake can-bridge for manual testing; `snapshot.py` reuses its DBC reader for `--demo`. It parses `SG_`/`VAL_` itself because the viewer proper must not.

### gui modules

| Module | Owns |
|---|---|
| `main_window.py` | Window, toolbar (server, connect, link lamp, DBC), left panel, LATEST panel, log strip, status bar, the 10 Hz drain, session restore. |
| `latest_model.py` | `LatestModel`: two-level `QAbstractItemModel` (frames → signals) over `FrameStore` + `FrameFilter`, with its own sort. |
| `history_window.py` | `HistoryWindow` and `HistoryModel`: one window per frame, change highlighting. Each refresh is a model reset, so the window re-selects the selected instances by sequence number. |
| `log_window.py` | `LogStrip` (counters, OPEN LOG) and `LogWindow` (live table; rows formatted only while open; filter proxy attached only while a filter is typed). |
| `widgets/frame_checklist.py` | Grouped checklist with ALL/NONE/INVERT, external search, dimmed unseen items. Adapted from canbus-mock. |
| `widgets/state_delegate.py` | Paints warn/error/changed cells in reverse video (the `::item` QSS rules make Qt ignore a model's BackgroundRole). Copied from canbus-mock. Python paint per cell is costly: History installs it on signal columns only. Text goes in the styled path's text rect so painted and styled cells align; a selected painted cell gets background-coloured top/bottom rules. |
| `theme.py` | Builds the whole QSS and `QPalette` from **one** phosphor colour. Copied from canbus-mock. |
| `crt.py` | Scanline + vignette overlay, one flattened pixmap per size. Copied from canbus-mock. |
| `layout.py` | `section` / `hint` / `panel` helpers. |
| `settings_dialog.py` | Phosphor, CRT, history depth. |
| `snapshot.py` | Offscreen render of the window to a PNG, optionally filled with demo frames. |
| `resources/fonts/` | Bundled IBM Plex Mono (+ OFL licence). |

## The receive pipeline

```
can-bridge ──Subscribe stream──▶ BridgeClient (thread) ──append FrameInstance──▶ intake deque
                                       │                                          │
                                       └─ link events, log entries ─▶ LogBook     │
                                                                                  ▼
           QTimer (10 Hz) drains ─▶ FrameStore.ingest() ─▶ changed IDs ─▶ LatestModel / HistoryWindows
```

- **One thread per connection.** `BridgeClient.start()` spawns a daemon thread that loops: open channel → wait until ready → `Subscribe(requests)` → iterate responses → on `grpc.RpcError` record the code, sleep `Backoff.next()` (interruptible), repeat. `Subscribe` returns before the server answers, so a rejected call looks opened: the backoff resets only after the stream delivered a frame or stayed open `STABLE_S`. `stop()` sets an event, cancels the call and closes the channel; the thread exits within one backoff tick.
- **The request side stays open.** `requests` is a generator that yields one `add` and then blocks on the stop event, so the stream lives until the user disconnects.
- **Conversion happens on the stream thread.** Each `SubscribeResponse` becomes a frozen `FrameInstance` (ID, name, source, timestamp ns, raw bytes, tuple of `Signal`) before it is queued. The GUI never touches protobuf objects.
- **Thread → GUI:** the intake is a `collections.deque` (append/popleft are atomic). Beyond `MAX_PENDING` queued instances the client drops and counts; the GUI logs the count. Link state is a plain attribute plus a deque of `LinkEvent`s. No Qt signal is emitted per frame: at kHz rates that starves the event loop.
- **GUI → thread:** only `start(address, ids)` and `stop()`. Changing address or DBC is stop + start.
- **Readiness:** LIVE is entered after `grpc.channel_ready_future` succeeds and `Subscribe` is called. can-bridge (grpc-go) sends response headers only with the first frame, so waiting for headers would leave an idle bus stuck in CONNECTING.
- **Closing channels:** `client._close` waits for grpc's connectivity poller thread (it runs up to 0.2 s after the readiness future is done) before `channel.close()`; closing under it raises `ValueError` in that thread.

## FrameStore

- Keyed by frame ID. Each `FrameState` holds: latest instance, count, `deque(maxlen=depth)` of instances (the history), `before_history` (the entry just older than the history, the baseline for the oldest row's Δt and change highlight), a deque of recent bridge timestamps for RATE, and the last timestamp per source (for dedupe and the backwards check).
- `ingest(instances) -> IngestResult(new_ids, changed_ids, log entries)`. Everything the GUI updates is derived from that result, so a 10 Hz tick touches only frames that actually changed (plus the AGE column, which the view repaints for visible frame rows).
- `set_depth(n)` rebuilds each history deque with the new `maxlen`, keeping the newest instances; when it trims, `before_history` becomes the newest trimmed entry.
- `now` is injected (`time.time_ns` by default) so RATE/AGE are unit-testable.

## LATEST model

- Internal pointers: top-level rows carry a null internal pointer, signal rows carry their parent row index + 1. No Python objects are handed to Qt as internal pointers (PySide6 does not keep them alive).
- The model holds a list of visible frame IDs in display order and, per frame, the visible signals. A filter change, CLEAR or DBC change is a model reset; a new frame is `rowsInserted`; a sort change is `layoutChanged` with top-level persistent indexes remapped, so selection and expansion survive. A frame whose signal list changes gets its children removed and re-inserted.
- **Value updates:** one `dataChanged` per tick spanning all frame rows and columns. QTreeView answers a multi-cell range by repainting the viewport, which refreshes visible signal rows too. Per-frame child `dataChanged` made Qt call back into `index()`/`parent()` ~70 000 times per 10 s and cost ~50 ms per tick at 4 kHz; keep value updates frame-wide.
- COUNT/RATE/AGE strings are formatted once per tick (`_live`), not on every paint; `data()` returns early for roles it never answers.
- Sorting by a live column (COUNT, RATE, AGE) re-sorts on every tick; with ~120 frames that is negligible.
- Expanded state lives in the main window (a set of IDs), applied after each layout change; filter-driven expansion does not modify it.

## GUI cost

The stream thread and the GUI share one GIL. Rules inherited from canbus-mock: nothing runs per frame on the GUI thread except `FrameStore.ingest` (a few dict and deque operations); refreshes stay at ≤10 Hz; closed windows format nothing (the log window and History windows rebuild their rows on show). Measure any new live widget with the devserver at `--rate 4000` (a saturated 500 kbit/s bus).

Measured 2026-11-01 (devserver at 4 000 frames/s, all 117 frames, tree fully expanded, three History windows and the log window open, CRT on): 4 007 frames/s received, nothing dropped, drain p50 8.9 ms / p95 13.4 ms, drain 5 % of wall time. With the machine loaded by other apps, the event loop (QSS painting) and the stream thread compete for the GIL: the tick rate falls to a few Hz and throughput to ~1–2 kHz, still without drops thanks to the intake queue. The next lever, if a real bus needs it, is moving `BridgeClient` into a subprocess (its own GIL) that ships batches of `FrameInstance`s over a pipe.

## gRPC stubs and the `can` name

- Generated code lives in `tools/grpc-gen/<pkg>/v1/` (buf, `scripts/generate.sh`), mirroring `services/grpc-gen/` for Go. The Python package of `can.proto` is therefore `can.v1`.
- **python-can must never be installed in this project.** Its top-level package is also `can`; being a regular package it wins over the generated namespace package regardless of `sys.path` order and the stubs fail to import. `cantools` depends on python-can, which is one more reason the viewer reads the DBC as plain text and leaves all decoding to can-bridge.
- `stubs.py` prepends the grpc-gen directory to `sys.path` and imports by module name, so `can_pb2_grpc`'s own `from can.v1 import can_pb2` resolves.
- Tests generate the same layout from `proto/perla/can/v1/can.proto` with `grpcio-tools` into a temp dir (see `tests/conftest.py`), so `uv run pytest` needs neither buf nor network.

## Theme rules

- Every colour comes from `theme.py`'s shade function over the phosphor colour plus the fixed background. Widgets don't hardcode colours.
- Warning and error states are dynamic properties (`state="warn"|"error"`) styled in the generated QSS; table cells use `StateDelegate`. Changed History cells use the error colours (full reverse video). Item-view selection is therefore a mid-tone bar (`SELECTION` shade, phosphor text), not reverse video, so a selected row never looks like a changed or error cell.
- The theme's `QToolButton` rule would also style a `QLineEdit`'s clear button (a `QToolButton` subclass) and push it out of the field; `QLineEdit QToolButton` resets it. Enable clear buttons with `theme.enable_clear_button`, which swaps the platform icon for a phosphor cross and is re-applied by `apply_theme`.
- `theme.py`, `crt.py` and `state_delegate.py` are copies of canbus-mock's. When one app's look changes, port the change to the other. Not yet ported back to canbus-mock: the mid-tone item selection, `enable_clear_button` and its `QLineEdit QToolButton` rule, StateDelegate's text alignment and selected rules, tree branch arrows (`QTreeView::branch:has-children`) and the `QFrame[role="strip"] QLabel[state=…]` rules (without them a warn/error label inside a strip is invisible).
