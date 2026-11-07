import json

from itest.frames import parse_spec
from itest.mqtt import matches


def update(name, **signals):
    return {"type": "update", "message_name": name,
            "entry": {"signals": [{"name": k, "value": v, "unit": ""} for k, v in signals.items()], "timestamp": "t"}}


def test_array_with_the_frames_matches():
    payload = json.dumps([update("A", x=1.0), update("B", y=77)]).encode()
    assert matches(payload, [parse_spec("B:y=77"), parse_spec("A:x=1")])


def test_wrong_value_missing_frame_or_non_array_do_not_match():
    payload = json.dumps([update("B", y=76)]).encode()
    assert not matches(payload, [parse_spec("B:y=77")])
    assert not matches(payload, [parse_spec("C:y=76")])
    assert not matches(json.dumps(update("B", y=77)).encode(), [parse_spec("B:y=77")])
    assert not matches(b"not json", [parse_spec("B:y=77")])
