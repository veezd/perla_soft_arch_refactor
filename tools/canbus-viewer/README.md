# canbus-viewer

Live viewer for the CAN traffic seen by `services/can-bridge`. It connects to the bridge over gRPC as an ordinary client, subscribes to every frame in `can-db/CAN_DB.dbc`, and shows:

- **LATEST**: one row per frame with its newest decoded signal values, count, rate and age, filterable as you type by ID, frame name, signal name, and by a per-node frame checklist.
- **History**: double-click a frame to see its last N instances (time, Δt, RX/TX, raw bytes, every signal), changed values highlighted.
- **Log**: warnings and errors (connection, stubs, DBC, anomalies in the stream) counted on the main screen, listed in a separate window.

All decoding is done by can-bridge; the viewer only displays.

## Setup

Requires Linux, [uv](https://docs.astral.sh/uv/), and the monorepo's generated gRPC code:

```bash
../../scripts/generate.sh     # from this directory; needs buf and go; writes tools/grpc-gen/
uv run canbus-viewer          # first run installs dependencies
```

Enter the bridge address (default `localhost:50051`) and press CONNECT. Without a running bridge, `uv run python -m canbus_viewer.devserver` starts a fake one with synthetic traffic.

## Development

```bash
uv run pytest
```

See [AGENTS.md](AGENTS.md) for the invariants, [docs/SPEC.md](docs/SPEC.md) for the full behaviour and [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the code structure.
