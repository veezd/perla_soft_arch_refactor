"""Minimal MQTT 3.1.1 subscriber (stdlib only) for the telemetry-uplink scenario: waits for a
publish on a topic whose payload is a JSON array of legacy `update` objects that contains
the given frames. Only needs the `mosquitto` broker binary, not mosquitto-clients."""

from __future__ import annotations

import json
import socket
import sys
import time

from itest.frames import SpecError, parse_spec


def _varlen(n: int) -> bytes:
    out = bytearray()
    while True:
        digit, n = n % 128, n // 128
        out.append(digit | (0x80 if n else 0))
        if not n:
            return bytes(out)


def _str(s: str) -> bytes:
    b = s.encode()
    return len(b).to_bytes(2, "big") + b


def _recv_exact(sock: socket.socket, n: int) -> bytes:
    buf = b""
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise ConnectionError("broker closed the connection")
        buf += chunk
    return buf


def _read_packet(sock: socket.socket) -> tuple[int, bytes]:
    first = _recv_exact(sock, 1)[0]
    length, shift = 0, 0
    while True:
        b = _recv_exact(sock, 1)[0]
        length |= (b & 0x7F) << shift
        shift += 7
        if not b & 0x80:
            break
    return first, _recv_exact(sock, length)


def matches(payload: bytes, wanted: list) -> bool:
    """True when the payload is a JSON array with an update object for every wanted FrameSpec."""
    try:
        data = json.loads(payload)
    except ValueError:
        return False
    if not isinstance(data, list):
        return False
    for spec in wanted:
        if not any(_item_matches(item, spec) for item in data):
            return False
    return True


def _item_matches(item: object, spec) -> bool:
    if not isinstance(item, dict) or item.get("type") != "update" or item.get("message_name") != spec.name:
        return False
    signals = {s.get("name"): s.get("value") for s in (item.get("entry") or {}).get("signals") or []}
    for name, want in spec.values.items():
        got = signals.get(name)
        if not isinstance(got, (int, float)) or abs(got - want) > 1e-6:
            return False
    return True


def run_mqtt(args) -> int:
    try:
        wanted = [parse_spec(s) for s in args.frames]
    except SpecError as e:
        print(f"mqtt: {e}", file=sys.stderr)
        return 2
    deadline = time.monotonic() + args.timeout
    seen = 0
    last = ""
    try:
        sock = socket.create_connection((args.host, args.port), timeout=5)
        sock.sendall(b"\x10" + _varlen(10 + len(_str("itest")) ) + b"\x00\x04MQTT\x04\x02\x00\x1e" + _str("itest"))
        kind, body = _read_packet(sock)
        if kind >> 4 != 2 or body[1] != 0:
            print(f"mqtt: CONNECT refused: {body!r}", file=sys.stderr)
            return 1
        sock.sendall(b"\x82" + _varlen(2 + len(_str(args.topic)) + 1) + b"\x00\x01" + _str(args.topic) + b"\x01")
        kind, _ = _read_packet(sock)
        if kind >> 4 != 9:
            print("mqtt: no SUBACK", file=sys.stderr)
            return 1
        while time.monotonic() < deadline:
            sock.settimeout(max(0.05, min(1.0, deadline - time.monotonic())))
            try:
                first, body = _read_packet(sock)
            except socket.timeout:
                continue
            if first >> 4 != 3:
                continue
            qos = (first >> 1) & 3
            tlen = int.from_bytes(body[:2], "big")
            pos = 2 + tlen
            if qos:
                sock.sendall(b"\x40\x02" + body[pos : pos + 2])
                pos += 2
            payload = body[pos:]
            seen += 1
            last = payload[:200].decode(errors="replace")
            if matches(payload, wanted):
                print(f"PASS: publish #{seen} on {args.topic!r} is a JSON array with {', '.join(s.name for s in wanted)}")
                return 0
    except (OSError, ConnectionError) as e:
        print(f"mqtt: {e}", file=sys.stderr)
        return 1
    print(f"FAIL: no publish on {args.topic!r} with {', '.join(s.name for s in wanted)} within {args.timeout:g} s "
          f"({seen} publish(es) seen, last starts: {last!r})")
    return 1
