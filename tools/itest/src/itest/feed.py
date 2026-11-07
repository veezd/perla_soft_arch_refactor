"""Frame feeder: sends the given frames on a vcan interface at a fixed rate."""

from __future__ import annotations

import signal
import sys
import threading
import time
from pathlib import Path

from itest.cantx import CanSender, CanTxError
from itest.dbc import Dbc, DbcError
from itest.frames import SpecError, encode_spec, parse_spec
from itest.pred import PredicateError
from itest.stubs import StubsError, load_stubs, repo_root
from itest.watch import Watcher, collect_kinds, parse_check, wait_checks


def default_dbc() -> Path:
    return repo_root() / "can-db" / "CAN_DB.dbc"


def run_feed(args) -> int:
    try:
        dbc = Dbc.load(Path(args.dbc) if args.dbc else default_dbc())
        frames = [encode_spec(dbc, parse_spec(s)) for s in args.specs]
        checks = [parse_check(c) for c in args.expect_after]
    except (DbcError, SpecError, PredicateError) as e:
        print(f"feed: {e}", file=sys.stderr)
        return 2
    if args.hz <= 0:
        print("feed: --hz must be positive", file=sys.stderr)
        return 2
    if checks and not args.state_addr and any(c.kind != "health" for c in checks):
        print("feed: --expect-after on a state kind needs --state-addr", file=sys.stderr)
        return 2

    watcher = None
    if checks:
        try:
            kinds, want_health = collect_kinds(checks, [])
            watcher = Watcher(load_stubs(), args.state_addr, args.health_addr, kinds, want_health)
            watcher.wait_first(3.0)
        except (StubsError, PredicateError) as e:
            print(f"feed: {e}", file=sys.stderr)
            return 2

    try:
        sender = CanSender(args.iface)
    except CanTxError as e:
        print(f"feed: {e}", file=sys.stderr)
        return 2

    stop = threading.Event()
    for sig in (signal.SIGTERM, signal.SIGINT):
        signal.signal(sig, lambda *_: stop.set())

    period = 1.0 / args.hz
    max_ticks = args.count or (max(1, round(args.duration * args.hz)) if args.duration else 0)  # 0 = until signalled
    ticks = 0
    t0 = time.monotonic()
    try:
        while not stop.is_set():
            for can_id, extended, data in frames:
                sender.send(can_id, extended, data)
            ticks += 1
            if max_ticks and ticks >= max_ticks:
                break
            if stop.wait(max(0.0, t0 + ticks * period - time.monotonic())):
                break
    except CanTxError as e:
        print(f"feed: {e}", file=sys.stderr)
        return 1
    finally:
        sender.close()
    t_end_wall, t_end_mono = time.time(), time.monotonic()
    print(f"feed: sent {ticks} x {len(frames)} frame(s) at {args.hz:g} Hz", file=sys.stderr)

    if watcher is None:
        return 0
    try:
        outcome = wait_checks(watcher, checks, t_end_wall + args.within_ms / 1000.0, only_after_mono=t_end_mono)
    except PredicateError as e:
        print(f"feed: {e}", file=sys.stderr)
        return 2
    finally:
        watcher.stop()
    if outcome.ok:
        print(f"PASS: after the last frame, all checks held within {outcome.elapsed_s * 1000:.0f} ms (limit {args.within_ms:g} ms)")
        return 0
    print(f"FAIL: checks did not hold within {args.within_ms:g} ms after the last frame\n{outcome.report}")
    return 1


