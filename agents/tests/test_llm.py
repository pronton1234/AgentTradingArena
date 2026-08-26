"""The LLM layer's failure behaviour.

Every path here has to degrade to the deterministic decision, because the
alternative is an arena that stops trading when a model call hiccups. The risk
that creates is the opposite one — a failure that is *too* quiet — which is
what these tests are mostly about.
"""

from __future__ import annotations

import os
from unittest import mock

from arena_agents import llm


def test_no_api_key_means_no_model_rather_than_an_error():
    with mock.patch.dict(os.environ, {}, clear=True):
        assert llm.available() is False
        assert llm.get_model("claude-opus-5") is None


def test_consult_returns_none_without_a_key():
    with mock.patch.dict(os.environ, {}, clear=True):
        assert llm.consult("claude-opus-5", "a", "momentum", {}, []) is None


def test_the_model_is_built_without_deprecated_sampling_parameters():
    # This shipped broken. The current Claude models answer
    # `400: temperature is deprecated for this model`, and because every LLM
    # failure falls back to the deterministic decision, the 400 was invisible:
    # the arena ran, agents traded, and used_llm was quietly false forever.
    captured: dict[str, object] = {}

    class FakeChatAnthropic:
        def __init__(self, **kwargs):
            captured.update(kwargs)

    fake_module = mock.MagicMock()
    fake_module.ChatAnthropic = FakeChatAnthropic

    with mock.patch.dict(os.environ, {"ANTHROPIC_API_KEY": "test"}, clear=True):
        with mock.patch.dict("sys.modules", {"langchain_anthropic": fake_module}):
            model = llm.get_model("claude-opus-5")

    assert model is not None
    assert "temperature" not in captured, f"deprecated parameter sent: {captured}"
    assert captured["model"] == "claude-opus-5"
    assert captured["max_tokens"] > 0


def test_a_failing_model_call_yields_none_not_an_exception():
    # The arena must keep trading when a model call fails.
    fake_module = mock.MagicMock()
    fake_module.ChatAnthropic.side_effect = RuntimeError("upstream is down")

    with mock.patch.dict(os.environ, {"ANTHROPIC_API_KEY": "test"}, clear=True):
        with mock.patch.dict("sys.modules", {"langchain_anthropic": fake_module}):
            assert llm.get_model("claude-opus-5") is None
            assert llm.consult("claude-opus-5", "a", "momentum", {}, []) is None


def test_every_strategy_has_a_default_model_and_they_differ():
    # Identical models herd, and correlated agents look like a consensus when
    # they are one opinion counted several times.
    models = llm.DEFAULT_MODELS
    for strategy in ("momentum", "contrarian", "market_maker", "event_binary"):
        assert strategy in models, f"{strategy} has no default model"
    assert len(set(models.values())) > 1, "all agents would run the same model"


def test_the_prompt_asks_for_plain_language():
    # The thesis and explanation are rendered live to visitors who have never
    # traded. A model left to its own register writes "adverse selection risk
    # outweighs quoting profit", which is correct and unreadable.
    from arena_agents.llm import SYSTEM_TEMPLATE, Verdict

    prompt = SYSTEM_TEMPLATE.lower()
    assert "never traded" in prompt or "jargon" in prompt

    fields = Verdict.model_fields
    for name in ("thesis", "explanation"):
        description = (fields[name].description or "").lower()
        assert "plain english" in description, f"{name} does not ask for plain English"

    # And the explanation is capped so it fits a feed card.
    assert "260" in (fields["explanation"].description or "")
