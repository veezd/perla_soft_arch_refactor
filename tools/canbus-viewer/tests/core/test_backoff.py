from canbus_viewer.core.backoff import Backoff


def test_backoff_doubles_up_to_the_cap_and_resets():
    b = Backoff()
    assert [b.next() for _ in range(6)] == [0.5, 1.0, 2.0, 4.0, 5.0, 5.0]
    b.reset()
    assert b.next() == 0.5
