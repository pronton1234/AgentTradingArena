"""Cross-language contract tests.

`schemas/fixtures/decision_request.json` and `decision_response.json` are parsed
by the Rust engine's test suite and by this one. Both hand-write their types, and
these files are what stops them drifting apart. The fixtures deliberately include
the awkward cases: nulls where an indicator has not formed, a closed market, a
binary event contract alongside a crypto pair, and every action variant.
"""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from arena_agents.contract import DecisionRequest, DecisionResponse
from arena_agents.registry import decide
from arena_agents.tools import BundleContext, make_tools

FIXTURES = Path(__file__).resolve().parents[2] / "schemas" / "fixtures"


def load(name: str) -> dict:
    return json.loads((FIXTURES / f"{name}.json").read_text())


def test_the_golden_request_parses():
    req = DecisionRequest.model_validate(load("decision_request"))
    assert req.agent_name == "momentum-opus"
    assert req.mode == "live"
    assert len(req.instruments) == 3
    assert req.allow_llm is True
    assert req.config["model"] == "claude-opus-5"


def test_history_and_technicals_survive_the_pair_encoding():
    # Rust serializes these as lists of (symbol, value) pairs, not maps. Getting
    # this wrong is silent: you get an empty dict and an agent that never trades.
    req = DecisionRequest.model_validate(load("decision_request"))
    history = dict(req.history)
    technicals = dict(req.technicals)
    assert set(history) == {"BTC-USD", "AAPL"}
    assert len(history["BTC-USD"]) == 2
    assert technicals["BTC-USD"].rsi == pytest.approx(63.4)


def test_unformed_indicators_arrive_as_none_not_zero():
    # A zero RSI and an absent RSI mean very different things to a strategy.
    req = DecisionRequest.model_validate(load("decision_request"))
    aapl = dict(req.technicals)["AAPL"]
    assert aapl.rsi is None
    assert aapl.ema_fast is None
    assert aapl.momentum == pytest.approx(0.0093)


def test_the_instrument_class_field_is_reachable_despite_being_a_keyword():
    req = DecisionRequest.model_validate(load("decision_request"))
    classes = {i.symbol: i.class_ for i in req.instruments}
    assert classes["BTC-USD"] == "crypto"
    assert classes["AAPL"] == "equity"
    assert classes["KXBTCD-25JAN01-B100000"] == "event"


def test_a_closed_market_round_trips_as_closed():
    req = DecisionRequest.model_validate(load("decision_request"))
    assert next(i for i in req.instruments if i.symbol == "AAPL").is_open is False


def test_the_golden_response_parses_every_action_variant():
    resp = DecisionResponse.model_validate(load("decision_response"))
    kinds = [a.type for a in resp.actions]
    assert kinds == ["cancel_order", "place_order", "write_note", "hold"]
    assert resp.reasoning.used_llm is True
    assert resp.reasoning.model == "claude-opus-5"


def test_a_response_we_produce_matches_the_fixture_shape():
    # Serialize one of our own responses and confirm every key in the golden
    # response is present. This is the direction that catches a field we
    # dropped.
    req = DecisionRequest.model_validate(load("decision_request"))
    produced = json.loads(decide(req).model_dump_json())
    expected = load("decision_response")
    assert set(expected) <= set(produced)
    assert set(expected["reasoning"]) <= set(produced["reasoning"])


def test_an_unknown_field_from_a_newer_engine_does_not_break_us():
    # The Rust side may add a field before this side knows about it. That must
    # not take the agent service down.
    raw = load("decision_request")
    raw["some_future_field"] = {"nested": [1, 2, 3]}
    raw["quotes"][0]["future_quote_field"] = 1.0
    req = DecisionRequest.model_validate(raw)
    assert req.quotes[0].symbol == "BTC-USD"


def test_the_golden_request_drives_a_real_decision():
    req = DecisionRequest.model_validate(load("decision_request"))
    req.allow_llm = False  # no API key in tests
    resp = decide(req)
    assert resp.error is None
    assert resp.actions
    assert resp.reasoning.thesis


def test_every_tool_works_against_the_golden_request():
    req = DecisionRequest.model_validate(load("decision_request"))
    ctx = BundleContext(req)
    tools = make_tools(ctx)
    assert len(tools) >= 8, "the resume claims 8+ tools; keep it true"

    args = {
        "get_quote": {"symbol": "BTC-USD"},
        "get_price_history": {"symbol": "BTC-USD", "window": 10},
        "get_technicals": {"symbol": "BTC-USD"},
        "get_order_book": {"symbol": "BTC-USD", "depth": 3},
        "get_market_calendar": {"symbol": "AAPL"},
        "get_event_market": {"symbol": "KXBTCD-25JAN01-B100000"},
        "place_order": {"symbol": "BTC-USD", "side": "buy", "qty": 0.01},
        "cancel_order": {"order_id": 8812},
        "write_strategy_note": {"note": "test"},
    }
    for tool in tools:
        result = tool.invoke(args.get(tool.name, {}))
        assert isinstance(result, str) and result, f"{tool.name} returned nothing"
        assert '"error"' not in result or tool.name in (), f"{tool.name} errored: {result}"


def test_the_event_tool_recognises_a_binary_market_and_rejects_a_price_one():
    req = DecisionRequest.model_validate(load("decision_request"))
    ctx = BundleContext(req)
    tools = {t.name: t for t in make_tools(ctx)}

    event = json.loads(tools["get_event_market"].invoke({"symbol": "KXBTCD-25JAN01-B100000"}))
    assert event["implied_probability"] == pytest.approx(0.325)
    assert "Will BTC close above" in event["title"]

    not_event = json.loads(tools["get_event_market"].invoke({"symbol": "BTC-USD"}))
    assert "error" in not_event


def test_the_calendar_tool_distinguishes_continuous_from_session_markets():
    req = DecisionRequest.model_validate(load("decision_request"))
    tools = {t.name: t for t in make_tools(BundleContext(req))}
    btc = json.loads(tools["get_market_calendar"].invoke({"symbol": "BTC-USD"}))
    aapl = json.loads(tools["get_market_calendar"].invoke({"symbol": "AAPL"}))
    assert btc["trades_continuously"] is True and btc["is_open"] is True
    assert aapl["trades_continuously"] is False and aapl["is_open"] is False


def test_a_null_config_from_the_engine_does_not_break_the_request():
    # This shipped broken once: Rust serialized an absent config as JSON null,
    # Pydantic required a dict, and every single decision came back 422 while
    # the backtest reported a perfectly healthy zero trades.
    raw = load("decision_request")
    raw["config"] = None
    req = DecisionRequest.model_validate(raw)
    assert req.config == {}


@pytest.mark.parametrize(
    "field", ["instruments", "quotes", "history", "technicals", "books",
              "open_orders", "recent_trades", "public_trades", "leaderboard",
              "strategy_notes", "config"]
)
def test_any_null_container_is_coerced_to_its_default(field):
    raw = load("decision_request")
    raw[field] = None
    req = DecisionRequest.model_validate(raw)
    assert getattr(req, field) in ([], {}), f"{field} did not fall back to a default"


def test_a_decision_still_runs_with_every_container_nulled():
    raw = load("decision_request")
    for f in ("instruments", "quotes", "history", "technicals", "books", "config"):
        raw[f] = None
    resp = decide(DecisionRequest.model_validate(raw))
    assert resp.error is None
