# canbus-mock

Mock CAN bus for testing the EV software without the car. It transmits raw frames on a Linux SocketCAN interface in one of two modes:

- **REPLAY** plays back a recorded CSV/Parquet log (`timestamp,frame_name,sig_name,sig_val,unit`) with the original delays between frames. It can be filtered by time window and by frame, looped, paused, sped up or slowed down, and you can seek within it.
- **GENERATOR** synthesises frames from `can-db/CAN_DB.dbc`. You pick frames, periods and per-signal constant or random values, and choose periodic, sequential or random scheduling. Values the DBC can't represent are rejected.

## Setup

Requires Linux, [uv](https://docs.astral.sh/uv/) and, for testing without hardware, a virtual CAN interface:

```bash
sudo ./scripts/setup-vcan.sh        # creates + raises vcan0
uv run canbus-mock                  # first run installs dependencies
```

To watch what is sent: `candump -ta vcan0` (from `can-utils`).

A real `can0` must be configured (bitrate, up) outside the app, e.g. `sudo ip link set can0 up type can bitrate 500000`.

## Development

```bash
uv run pytest
```

See [AGENTS.md](AGENTS.md) for the invariants, [docs/SPEC.md](docs/SPEC.md) for the full behaviour and [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the code structure.
