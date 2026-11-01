# canbus-viewer

A PySide6 desktop tool that subscribes to every frame `services/can-bridge` publishes over gRPC and shows the latest decoded values in a filterable tree, with per-frame history windows and a log. Sister app of `tools/canbus-mock`, which shares its look.

## Docs
- [docs/SPEC.md](docs/SPEC.md): the behavioural source of truth. Read it before changing what the app *does*. Update it in the same change when behaviour changes on purpose.
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): module map, receive pipeline, threading, the `can` package clash, theme rules. Read it before adding a module, touching `core/client.py` or `core/store.py`, or passing data between the stream thread and the GUI.

## Commands (run from this directory)
- `../../scripts/generate.sh` (repo root, needs buf + go) generates the gRPC stubs into `tools/grpc-gen/`. The app shows an error until they exist.
- `uv run canbus-viewer` starts the app.
- `uv run pytest` runs the core unit tests, the client tests against an in-process fake can-bridge (`tests/fakes.py`) and offscreen GUI smoke tests. Test stubs are generated from `proto/` by grpcio-tools, so buf is not needed.
- `uv run python -m canbus_viewer.gui.snapshot OUT.png [--demo] [--expand N] [--filter TEXT] [--history FRAME_NAME] [--log] [--phosphor HEX]` renders the window offscreen to a PNG (`--history`/`--log` also write `OUT-history.png`/`OUT-log.png`; prefix `SNAP_SIZE=1280x720` for the smallest supported screen). `--demo` fills it with synthetic frames. Use it to look at any UI change.
- `uv run python -m canbus_viewer.devserver [--addr localhost:50051] [--rate 2000]` runs a fake can-bridge that streams synthetic frames for every DBC ID: manual testing without SocketCAN or Go.

## Invariants
- The viewer decodes and encodes nothing. Every displayed value comes from a `can.v1.Frame`. The DBC is read only for ID, name and sender of each `BO_`.
- `src/canbus_viewer/core/` is pure Python with no Qt. Every core change ships with pytest coverage written first. GUI code stays thin glue over core.
- python-can and cantools stay out of the dependency tree (they shadow the generated `can.v1` package).
- The stream thread is the only gRPC caller. It hands `FrameInstance`s to the GUI through a deque drained by a 10 Hz QTimer; no Qt signal per frame.
- The UI is monochrome: every colour derives from the single phosphor colour in `gui/theme.py`; warnings, errors and changes use reverse video.

## End-to-end test with the real bridge
On the can-bridge side: `go run . -i vcan0` in `services/can-bridge` (after `scripts/generate.sh`); feed the bus with `tools/canbus-mock` (GENERATOR) or `cansend`. A private vcan without root: `unshare -rn sh -c 'ip link set lo up && ip link add vcan0 type vcan && ip link set up vcan0 && …'`, running the bridge, a sender and the viewer inside the same namespace (`lo` must be up or the gRPC channel never becomes ready). `cansend` frames come from this host, so the bridge reports them as TX.
