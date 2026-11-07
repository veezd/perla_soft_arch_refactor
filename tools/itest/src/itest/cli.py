"""itest: helpers called by scripts/itest.sh.

  itest feed    FRAME:sig=val ...   send frames on vcan at a fixed rate (optionally check state after the last one)
  itest expect  --check 'kind: ...' wait until predicates hold on vehicle-state / health-monitor streams
  itest mqtt    --frame ...         wait for a `messages` publish with the given frames
  itest encode  FRAME:sig=val       print the payload hex (for grepping the logger CSV)
  itest odo     FILE                read odometer.json (optionally wait until total_km exceeds a value)

Exit codes: 0 ok, 1 assertion failed or timed out, 2 usage/config error.
"""

from __future__ import annotations

import argparse
import json
import sys
import time
from pathlib import Path

from itest.dbc import Dbc, DbcError
from itest.feed import default_dbc, run_feed
from itest.frames import SpecError, encode_spec, parse_spec
from itest.mqtt import run_mqtt
from itest.pred import PredicateError
from itest.stubs import StubsError, load_stubs
from itest.watch import Watcher, collect_kinds, parse_check, wait_checks


def _build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(prog="itest", description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="cmd", required=True)

    f = sub.add_parser("feed", help="send frames on a vcan interface")
    f.add_argument("specs", nargs="+", metavar="SPEC", help="FRAME:signal=value[,signal=value] or FRAME:raw=HEX")
    f.add_argument("--iface", default="vcan0")
    f.add_argument("--hz", type=float, default=10.0, help="ticks per second, every tick sends every SPEC")
    f.add_argument("--duration", type=float, default=0.0, help="seconds to feed (0 = until SIGTERM)")
    f.add_argument("--count", type=int, default=0, help="number of ticks (overrides --duration)")
    f.add_argument("--dbc", default="", help="DBC file (default: can-db/CAN_DB.dbc of the repo)")
    f.add_argument("--expect-after", action="append", default=[], metavar="CHECK",
                   help="check that must hold within --within-ms after the LAST frame (repeatable)")
    f.add_argument("--within-ms", type=float, default=400.0)
    f.add_argument("--state-addr", default="")
    f.add_argument("--health-addr", default="")

    e = sub.add_parser("expect", help="wait until checks hold on the gRPC streams")
    e.add_argument("--check", action="append", required=True, metavar="CHECK", help="'kind: pred and pred' (repeatable)")
    e.add_argument("--state-addr", default="", help="vehicle-state address")
    e.add_argument("--health-addr", default="", help="health-monitor address")
    e.add_argument("--timeout", type=float, default=5.0, help="seconds")
    e.add_argument("--t0", type=float, default=0.0, help="start of the time budget, epoch seconds (default: now)")
    e.add_argument("--ordered", action="store_true", help="each check must be satisfied after the previous one")
    e.add_argument("--also", action="append", default=[], metavar="KIND", help="also subscribe to this state kind")
    e.add_argument("--ready-file", default="", help="create this file once the streams are connected")

    m = sub.add_parser("mqtt", help="wait for a publish carrying the given frames")
    m.add_argument("--host", default="127.0.0.1")
    m.add_argument("--port", type=int, required=True)
    m.add_argument("--topic", default="messages")
    m.add_argument("--timeout", type=float, default=10.0)
    m.add_argument("--frame", dest="frames", action="append", required=True, metavar="SPEC")

    n = sub.add_parser("encode", help="print the payload hex of a frame spec")
    n.add_argument("spec")
    n.add_argument("--dbc", default="")

    o = sub.add_parser("odo", help="print total_km from odometer.json")
    o.add_argument("file")
    o.add_argument("--above", type=float, default=None, help="wait until total_km is greater than this")
    o.add_argument("--timeout", type=float, default=10.0)
    return p


def run_expect(args) -> int:
    try:
        checks = [parse_check(c) for c in args.check]
        for k in args.also:
            parse_check(f"{k}: x set")  # validates the kind name
        kinds, want_health = collect_kinds(checks, args.also)
        watcher = Watcher(load_stubs(), args.state_addr or None, args.health_addr or None, kinds, want_health)
    except (PredicateError, StubsError) as e:
        print(f"expect: {e}", file=sys.stderr)
        return 2
    try:
        if args.ready_file:
            watcher.wait_first(2.0)
            time.sleep(0.1)  # the server registers the subscriber right after the cached values
            Path(args.ready_file).touch()
        deadline = (args.t0 or time.time()) + args.timeout
        try:
            outcome = wait_checks(watcher, checks, deadline, ordered=args.ordered)
        except PredicateError as e:
            print(f"expect: {e}", file=sys.stderr)
            return 2
    finally:
        watcher.stop()
    label = "; ".join(args.check)
    if outcome.ok:
        print(f"PASS ({outcome.elapsed_s:.2f} s): {label}")
        return 0
    print(f"FAIL (timeout {args.timeout:g} s): {label}\n{outcome.report}")
    return 1


def run_encode(args) -> int:
    try:
        _, _, data = encode_spec(Dbc.load(Path(args.dbc) if args.dbc else default_dbc()), parse_spec(args.spec))
    except (DbcError, SpecError) as e:
        print(f"encode: {e}", file=sys.stderr)
        return 2
    print(data.hex().upper())
    return 0


def run_odo(args) -> int:
    deadline = time.monotonic() + args.timeout
    while True:
        try:
            doc = json.loads(Path(args.file).read_text())
            km = float(doc["total_km"])
            if doc.get("format") != 1:
                raise ValueError(f"unexpected format {doc.get('format')!r}")
        except (OSError, ValueError, KeyError, TypeError) as e:
            print(f"odo: cannot read {args.file}: {e}", file=sys.stderr)
            return 1
        if args.above is None or km > args.above:
            print(repr(km))  # full precision: callers compare with >=
            return 0
        if time.monotonic() >= deadline:
            print(f"odo: total_km {km!r} did not exceed {args.above!r} within {args.timeout:g} s", file=sys.stderr)
            return 1
        time.sleep(0.05)


def main(argv: list[str] | None = None) -> int:
    args = _build_parser().parse_args(argv)
    return {"feed": run_feed, "expect": run_expect, "mqtt": run_mqtt, "encode": run_encode, "odo": run_odo}[args.cmd](args)


if __name__ == "__main__":
    sys.exit(main())
