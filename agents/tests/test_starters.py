"""The Python starter server has to reproduce the arena's signature scheme.

Checked against schemas/fixtures/webhook_signature.json, which is generated
from the Go signer that actually sends the requests. A starter that has quietly
drifted is worse than no starter at all: it fails at the one moment its author
cannot debug it, with a 401 and nothing else to go on.
"""

from __future__ import annotations

import hashlib
import hmac
import importlib.util
import json
import time
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
FIXTURE = json.loads((ROOT / "schemas" / "fixtures" / "webhook_signature.json").read_text())


def load_starter(api_key: str):
    """Import the starter fresh, with a chosen API key in its environment."""
    import os

    previous = os.environ.get("ARENA_API_KEY")
    os.environ["ARENA_API_KEY"] = api_key
    try:
        spec = importlib.util.spec_from_file_location(
            "arena_starter", ROOT / "starters" / "python" / "server.py"
        )
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        return module
    finally:
        if previous is None:
            os.environ.pop("ARENA_API_KEY", None)
        else:
            os.environ["ARENA_API_KEY"] = previous


@pytest.fixture(scope="module")
def starter():
    return load_starter(FIXTURE["api_key"])


def sign_now(body: bytes, api_key: str) -> tuple[str, str]:
    """Re-sign a body with a current timestamp, as the arena would."""
    secret = hashlib.sha256(api_key.encode()).hexdigest()
    timestamp = str(int(time.time()))
    mac = hmac.new(secret.encode(), digestmod=hashlib.sha256)
    mac.update(timestamp.encode())
    mac.update(b".")
    mac.update(body)
    return timestamp, mac.hexdigest()


# --- the signature scheme --------------------------------------------------


def test_it_derives_the_signing_secret_the_way_the_arena_does(starter):
    assert starter.signing_secret(FIXTURE["api_key"]) == FIXTURE["signing_secret"]


def test_it_accepts_a_genuine_fresh_request(starter):
    body = FIXTURE["body"].encode()
    timestamp, signature = sign_now(body, FIXTURE["api_key"])
    assert starter.authentic(body, timestamp, signature)


def test_it_refuses_a_body_altered_in_transit(starter):
    body = FIXTURE["body"].encode()
    timestamp, signature = sign_now(body, FIXTURE["api_key"])
    assert not starter.authentic(body.replace(b'"tick":3', b'"tick":9'), timestamp, signature)


def test_it_refuses_a_replayed_request_however_valid_its_signature(starter):
    # The fixture's own timestamp is fixed in the past. Its signature is
    # genuine, and it must still be refused.
    assert not starter.authentic(
        FIXTURE["body"].encode(), FIXTURE["timestamp"], FIXTURE["signature"]
    )


def test_it_refuses_a_signature_made_with_somebody_elses_key(starter):
    body = FIXTURE["body"].encode()
    timestamp, signature = sign_now(body, "ata_some_other_key")
    assert not starter.authentic(body, timestamp, signature)


def test_an_unconfigured_server_refuses_everything():
    # Otherwise an unconfigured server is an open one.
    blank = load_starter("")
    body = FIXTURE["body"].encode()
    timestamp, signature = sign_now(body, FIXTURE["api_key"])
    assert not blank.authentic(body, timestamp, signature)


def test_a_missing_or_malformed_header_is_refused_not_crashed(starter):
    body = FIXTURE["body"].encode()
    for timestamp, signature in [("", ""), ("not-a-number", "abc"), ("1735689600", "")]:
        assert not starter.authentic(body, timestamp, signature)


# --- the example strategy --------------------------------------------------


def test_it_holds_when_there_is_nothing_to_go_on(starter):
    assert starter.decide({})["actions"][0]["type"] == "hold"


def test_it_buys_when_the_fast_average_is_above_the_slow_one(starter):
    decision = starter.decide({
        "quotes": [{"symbol": "BTC-USD", "bid": 99, "ask": 100, "last": 100}],
        "technicals": [["BTC-USD", {"sma_fast": 110, "sma_slow": 100}]],
        "portfolio": {"cash": 10_000, "positions": []},
        "risk_limits": {"allowed_symbols": ["BTC-USD"], "max_order_notional": 5_000},
    })
    action = decision["actions"][0]
    assert action["type"] == "place_order"
    assert action["side"] == "buy"
    # Sized to the smaller of available cash and the per-order cap.
    assert action["qty"] == pytest.approx(50)


def test_it_sells_what_it_holds_when_the_trend_ends(starter):
    decision = starter.decide({
        "quotes": [{"symbol": "BTC-USD", "bid": 99, "ask": 100, "last": 100}],
        "technicals": [["BTC-USD", {"sma_fast": 90, "sma_slow": 100}]],
        "portfolio": {"cash": 0, "positions": [{"symbol": "BTC-USD", "qty": 2}]},
        "risk_limits": {"allowed_symbols": ["BTC-USD"], "max_order_notional": 5_000},
    })
    assert decision["actions"][0]["side"] == "sell"
    assert decision["actions"][0]["qty"] == 2


def test_it_waits_rather_than_acting_on_a_half_formed_indicator(starter):
    decision = starter.decide({
        "quotes": [{"symbol": "BTC-USD", "bid": 99, "ask": 100, "last": 100}],
        "technicals": [["BTC-USD", {"sma_fast": None, "sma_slow": 100}]],
        "risk_limits": {"allowed_symbols": ["BTC-USD"]},
    })
    assert decision["actions"][0]["type"] == "hold"


def test_what_it_returns_satisfies_the_wire_contract(starter):
    # The whole point. A starter that produces something the arena refuses has
    # taught its author the wrong shape.
    from arena_agents.contract import DecisionResponse

    bundle = json.loads((ROOT / "schemas" / "fixtures" / "decision_request.json").read_text())
    DecisionResponse.model_validate(starter.decide(bundle))
