from canbus_viewer.core.filtering import FrameFilter

SIGNALS = ("PRND", "Speed", "Steering")


def test_empty_filter_shows_everything():
    m = FrameFilter().match(0x3E1, "Dashboard_Control", SIGNALS)
    assert m is not None and m.signals is None and not m.expand


def test_hidden_ids_hide_the_frame_whatever_the_text():
    f = FrameFilter("dash", frozenset({0x3E1}))
    assert f.match(0x3E1, "Dashboard_Control", SIGNALS) is None


def test_name_match_is_case_insensitive_and_shows_all_signals():
    m = FrameFilter("dashBOARD").match(0x3E1, "Dashboard_Control", SIGNALS)
    assert m is not None and m.signals is None and not m.expand


def test_hex_id_match_ignores_0x_prefix():
    assert FrameFilter("0x3e1").match(0x3E1, "Dashboard_Control", SIGNALS) is not None
    assert FrameFilter("ff50").match(0x18FF50E5, "Charger1_STATIC_OUT", ()) is not None
    assert FrameFilter("3e2").match(0x3E1, "Dashboard_Control", SIGNALS) is None


def test_signal_only_match_narrows_signals_and_expands():
    m = FrameFilter("s").match(0x3E1, "Dashboard_Control", SIGNALS)
    assert m is not None and m.signals is None  # 's' is in the name too
    m = FrameFilter("spe").match(0x3E1, "Dashboard_Control", SIGNALS)
    assert m is not None and m.signals == ("Speed",) and m.expand


def test_no_match_hides_frame():
    assert FrameFilter("brake").match(0x3E1, "Dashboard_Control", SIGNALS) is None


def test_whitespace_only_text_is_empty():
    assert FrameFilter("   ").active is False
    assert FrameFilter("x").active is True
