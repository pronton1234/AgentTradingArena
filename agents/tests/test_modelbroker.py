"""How agent code reaches a model, and how it must not."""

from __future__ import annotations

import importlib

import pytest

from arena_agents.contract import DecisionRequest


def reload_with(monkeypatch, **env):
    """Re-import the module so its module-level configuration is re-read."""
    from arena_agents import modelbroker

    for key in ("ARENA_MODEL_BROKER_URL", "ARENA_ALLOW_DIRECT_MODEL_CALLS", "ANTHROPIC_API_KEY"):
        monkeypatch.delenv(key, raising=False)
    for key, value in env.items():
        monkeypatch.setenv(key, value)
    return importlib.reload(modelbroker)


@pytest.fixture
def request_fixture() -> DecisionRequest:
    return DecisionRequest.model_validate({})


def test_with_no_broker_and_no_opt_in_it_returns_nothing(monkeypatch, request_fixture):
    # The default. A key in the environment for some unrelated reason must not
    # become a key this function spends.
    broker = reload_with(monkeypatch, ANTHROPIC_API_KEY="sk-should-not-be-used")
    assert broker.ask(request_fixture, "what now?") == ""


def test_the_direct_path_needs_an_explicit_opt_in(monkeypatch, request_fixture):
    broker = reload_with(monkeypatch, ANTHROPIC_API_KEY="sk-x")
    assert broker.ALLOW_DIRECT_CALLS is False

    broker = reload_with(
        monkeypatch, ANTHROPIC_API_KEY="sk-x", ARENA_ALLOW_DIRECT_MODEL_CALLS="1"
    )
    assert broker.ALLOW_DIRECT_CALLS is True


def test_an_empty_prompt_is_never_sent(monkeypatch, request_fixture):
    broker = reload_with(monkeypatch, ARENA_MODEL_BROKER_URL="http://broker.invalid/x")
    assert broker.ask(request_fixture, "   ") == ""


def test_an_unreachable_broker_returns_an_empty_string_rather_than_raising(
    monkeypatch, request_fixture
):
    # An agent that crashes because someone else's service was down is an agent
    # that forfeits its turn over an outage it did not cause.
    broker = reload_with(monkeypatch, ARENA_MODEL_BROKER_URL="http://127.0.0.1:1/nothing")
    assert broker.ask(request_fixture, "what now?") == ""


def test_the_broker_is_preferred_over_the_direct_path(monkeypatch, request_fixture):
    broker = reload_with(
        monkeypatch,
        ARENA_MODEL_BROKER_URL="http://127.0.0.1:1/nothing",
        ANTHROPIC_API_KEY="sk-should-not-be-used",
        ARENA_ALLOW_DIRECT_MODEL_CALLS="1",
    )
    called = []
    monkeypatch.setattr(broker, "_ask_directly", lambda *a: called.append(1) or "direct")

    # The broker is unreachable, but the answer is still "" rather than a
    # fallback that spends the ambient key.
    assert broker.ask(request_fixture, "what now?") == ""
    assert not called, "it fell back to the ambient key while a broker was configured"
