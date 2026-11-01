import threading

from canbus_viewer.core.log import Level, LogBook


def test_counts_and_drain():
    book = LogBook(clock=lambda: 100.0)
    book.info("dbc", "loaded")
    book.warn("stream", "failed")
    book.error("stubs", "missing")
    book.warn("stream", "failed again")
    assert book.counts() == {Level.INFO: 1, Level.WARN: 2, Level.ERROR: 1}
    first = book.drain()
    assert [(e.level, e.source, e.message, e.t) for e in first] == [
        (Level.INFO, "dbc", "loaded", 100.0),
        (Level.WARN, "stream", "failed", 100.0),
        (Level.ERROR, "stubs", "missing", 100.0),
        (Level.WARN, "stream", "failed again", 100.0),
    ]
    assert book.drain() == []
    assert len(book.entries()) == 4


def test_capped_but_counts_keep_totals():
    book = LogBook(maxlen=3)
    for i in range(5):
        book.info("x", str(i))
    assert [e.message for e in book.entries()] == ["2", "3", "4"]
    assert book.counts()[Level.INFO] == 5


def test_once_logs_a_key_only_until_forgotten():
    book = LogBook()
    assert book.once(("unknown", 1), Level.WARN, "store", "unknown id")
    assert not book.once(("unknown", 1), Level.WARN, "store", "unknown id")
    assert book.once(("skew",), Level.WARN, "store", "skew")
    book.forget(lambda key: key[0] == "skew")
    assert book.once(("skew",), Level.WARN, "store", "skew")
    assert not book.once(("unknown", 1), Level.WARN, "store", "unknown id")
    assert book.counts()[Level.WARN] == 3


def test_clear_resets_entries_and_counts():
    book = LogBook()
    book.error("x", "y")
    book.clear()
    assert book.entries() == []
    assert book.counts() == {Level.INFO: 0, Level.WARN: 0, Level.ERROR: 0}


def test_thread_safe_appends():
    book = LogBook(maxlen=100_000)
    threads = [threading.Thread(target=lambda: [book.info("t", "m") for _ in range(2000)]) for _ in range(4)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    assert book.counts()[Level.INFO] == 8000
    assert len(book.drain()) == 8000
