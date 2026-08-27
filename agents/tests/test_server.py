

def test_a_lowercase_log_level_does_not_stop_the_service_starting(monkeypatch):
    """ARENA_LOG_LEVEL=info is the obvious thing to write.

    It used to crash this module on import — Python's logging wants "INFO" and
    uvicorn wants "info", and the two readers disagreed — which took down the
    agent service on a fresh deployment before anything could log why.
    """
    from arena_agents.server import log_level

    for value, expected in [
        ("info", "INFO"),
        ("INFO", "INFO"),
        ("  debug  ", "DEBUG"),
        ("warning", "WARNING"),
    ]:
        monkeypatch.setenv("ARENA_LOG_LEVEL", value)
        assert log_level() == expected


def test_a_nonsense_log_level_falls_back_rather_than_crashing(monkeypatch):
    # A service that will not boot is worse than one that is chattier than asked.
    from arena_agents.server import log_level

    for value in ["chatty", "", "   ", "11"]:
        monkeypatch.setenv("ARENA_LOG_LEVEL", value)
        assert log_level() == "INFO"

    monkeypatch.delenv("ARENA_LOG_LEVEL", raising=False)
    assert log_level() == "INFO"


def test_the_level_is_valid_for_pythons_logging(monkeypatch):
    import logging

    from arena_agents.server import log_level

    monkeypatch.setenv("ARENA_LOG_LEVEL", "info")
    # The call that used to raise.
    logging.getLogger("test-only").setLevel(log_level())
