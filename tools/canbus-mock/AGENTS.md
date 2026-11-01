# canbus-mock

A PySide6 desktop tool that transmits raw CAN frames on a SocketCAN interface. It has two modes: REPLAY (CSV/Parquet recordings with the exact recorded timing) and GENERATOR (frames synthesised from `can-db/CAN_DB.dbc`).

## Docs
- [docs/SPEC.md](docs/SPEC.md): the behavioural source of truth. Read it before changing what the app *does*. Update it in the same change when behaviour changes on purpose.
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): module map, send pipeline, threading invariants, theme rules. Read it before adding a module, touching `core/engine.py`, or passing data between the GUI and the send thread.

## Commands (run from this directory)
- `uv run canbus-mock` starts the app.
- `uv run pytest` runs the core unit tests.
- `uv run python -m canbus_mock.gui.snapshot OUT.png [--mode generator] [--recording PATH] [--phosphor HEX]` renders the window offscreen to a PNG (prefix `SNAP_SIZE=1280x720` to check the smallest supported screen). Use it to look at any UI change.
- `sudo ./scripts/setup-vcan.sh` creates and raises `vcan0`. `candump -ta vcan0` (can-utils) shows what the app sends.

## Invariants
- `src/canbus_mock/core/` is pure Python with no Qt. Every core change ships with pytest coverage written first. GUI code stays thin glue over core.
- Range and validation rules live only in `core/dbc.py` (`SignalSpec`). REPLAY, GENERATOR and profile loading all call it.
- The engine thread is the only sender. It hands records to the GUI through a deque drained by a QTimer. The GUI hands config to it by swapping immutable objects.
- The UI is monochrome: every colour derives from the single phosphor colour in `gui/theme.py`, and warnings and errors use markers plus reverse video.

## Testing on a bus without root
`unshare -rn sh -c 'ip link add vcan0 type vcan && ip link set up vcan0 && (candump -L vcan0 > cap.log &) && <command>'` creates a private vcan0 in a user network namespace. No sudo is needed, and the app's real SocketCAN path is exercised. Run the app or a driver script as `<command>` (offscreen: `QT_QPA_PLATFORM=offscreen`).

## Test data
- Sample recording: `~/Pobrane/silniki-wariujo.csv` (on the original developer's machine). Its rows are out of time order, and some `Pedals_JTSN_WORKS` instances lack signals. That is exactly what the carry-forward rule in SPEC handles.
- Keep fixture recordings small and inside `tests/fixtures/`.
