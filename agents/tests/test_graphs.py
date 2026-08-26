"""Behavioural tests for each agent graph.

These assert on *decisions*, not internals: given a market that looks like X,
does this personality do the thing its name promises? That is the level at which
a strategy is either right or wrong, and it survives refactoring the graph.
"""

from __future__ import annotations

import pytest

from arena_agents import decide
from factories import cancels, notes_written, orders, request


# --- momentum --------------------------------------------------------------


def test_momentum_buys_a_rising_market():
    r = decide(request("momentum", technicals={"momentum": 0.05, "trend_strength": 0.02, "rsi": 60}))
    placed = orders(r)
    assert len(placed) == 1
    assert placed[0].side == "buy"
    assert placed[0].qty > 0
    assert "climbing" in r.reasoning.thesis


def test_momentum_holds_when_the_trend_is_inside_the_noise_band():
    r = decide(request("momentum", technicals={"momentum": 0.002, "trend_strength": 0.001}))
    assert orders(r) == []
    assert r.actions[0].type == "hold"


def test_momentum_will_not_buy_when_the_trend_disagrees_with_momentum():
    # Price is up over the window but the fast average has crossed below the
    # slow one: the move is rolling over, and a momentum agent should wait.
    r = decide(request("momentum", technicals={"momentum": 0.05, "trend_strength": -0.01}))
    assert orders(r) == []


def test_momentum_exits_when_the_trend_it_bought_disappears():
    r = decide(
        request(
            "momentum",
            technicals={"momentum": -0.02, "trend_strength": -0.01},
            position_qty=5.0,
        )
    )
    placed = orders(r)
    assert len(placed) == 1
    assert placed[0].side == "sell"
    assert placed[0].qty == pytest.approx(5.0), "it should close the whole position"


def test_momentum_trims_size_when_the_market_is_already_overbought():
    calm = decide(request("momentum", technicals={"momentum": 0.05, "trend_strength": 0.02, "rsi": 55}))
    hot = decide(request("momentum", technicals={"momentum": 0.05, "trend_strength": 0.02, "rsi": 85}))
    assert orders(hot)[0].qty < orders(calm)[0].qty


def test_momentum_shorts_a_falling_market_when_allowed():
    r = decide(request("momentum", technicals={"momentum": -0.05, "trend_strength": -0.02, "rsi": 40}))
    assert orders(r)[0].side == "sell"


def test_momentum_will_not_short_when_shorting_is_disallowed():
    r = decide(
        request(
            "momentum",
            technicals={"momentum": -0.05, "trend_strength": -0.02},
            allow_short=False,
        )
    )
    assert orders(r) == []


# --- contrarian ------------------------------------------------------------


def test_contrarian_buys_a_market_stretched_below_its_mean():
    r = decide(request("contrarian", technicals={"zscore": -2.5, "realized_vol": 0.4}))
    placed = orders(r)
    assert len(placed) == 1
    assert placed[0].side == "buy"
    assert "cheap" in r.reasoning.thesis


def test_contrarian_sells_a_market_stretched_above_its_mean():
    r = decide(request("contrarian", technicals={"zscore": 2.5, "realized_vol": 0.4}))
    assert orders(r)[0].side == "sell"


def test_contrarian_ignores_ordinary_variance():
    r = decide(request("contrarian", technicals={"zscore": 1.0, "realized_vol": 0.4}))
    assert orders(r) == []


def test_contrarian_refuses_to_fade_a_volatile_regime():
    # The failure mode that ruins mean reversion: a "dislocation" that is really
    # a repricing. High realised volatility is the tell.
    r = decide(request("contrarian", technicals={"zscore": -3.0, "realized_vol": 5.0}))
    assert orders(r) == [], "a volatile regime is a repricing, not a dislocation"


def test_contrarian_sizes_up_on_a_bigger_dislocation():
    small = decide(request("contrarian", technicals={"zscore": -2.0, "realized_vol": 0.4}))
    large = decide(request("contrarian", technicals={"zscore": -4.0, "realized_vol": 0.4}))
    assert orders(large)[0].qty > orders(small)[0].qty


def test_contrarian_sizes_down_after_recent_failed_fades():
    notes = [{"ts": i, "note": "failed", "tag": "failed"} for i in range(4)]
    confident = decide(request("contrarian", technicals={"zscore": -3.0, "realized_vol": 0.4}))
    chastened = decide(
        request("contrarian", technicals={"zscore": -3.0, "realized_vol": 0.4}, notes=notes)
    )
    assert orders(chastened)[0].qty < orders(confident)[0].qty


def test_contrarian_takes_profit_once_the_market_reverts():
    r = decide(
        request("contrarian", technicals={"zscore": -0.1, "realized_vol": 0.4}, position_qty=3.0)
    )
    placed = orders(r)
    assert placed and placed[0].side == "sell"
    assert "back to normal" in r.reasoning.thesis


def test_contrarian_cuts_a_fade_that_keeps_extending():
    r = decide(
        request("contrarian", technicals={"zscore": -4.0, "realized_vol": 0.4}, position_qty=3.0)
    )
    placed = orders(r)
    assert placed and placed[0].side == "sell", "this is a repricing; cut rather than average down"
    assert notes_written(r), "and it should record the lesson"


# --- market maker ----------------------------------------------------------


def test_market_maker_quotes_both_sides():
    r = decide(request("market_maker", technicals={"realized_vol": 0.3}))
    placed = orders(r)
    assert len(placed) == 2
    assert {p.side for p in placed} == {"buy", "sell"}
    assert all(p.order_type == "limit" for p in placed)


def test_market_maker_quotes_outside_the_prevailing_touch():
    # Quoting at the touch means only being filled when the market runs you
    # over, which is the pure adverse-selection case.
    r = decide(request("market_maker", last=100.0, spread_frac=0.002, technicals={"realized_vol": 0.3}))
    bid = next(p for p in orders(r) if p.side == "buy").limit_price
    ask = next(p for p in orders(r) if p.side == "sell").limit_price
    assert bid < 100.0 - 0.1, f"bid {bid} sits at or inside the touch"
    assert ask > 100.0 + 0.1, f"ask {ask} sits at or inside the touch"


def test_market_maker_cancels_its_previous_quotes_before_requoting():
    existing = [
        {"order_id": 11, "symbol": "BTC-USD", "side": "buy", "qty": 1, "remaining": 1, "price": 99},
        {"order_id": 12, "symbol": "BTC-USD", "side": "sell", "qty": 1, "remaining": 1, "price": 101},
    ]
    r = decide(request("market_maker", technicals={"realized_vol": 0.3}, open_orders=existing))
    assert {c.order_id for c in cancels(r)} == {11, 12}


def test_market_maker_skews_its_quotes_against_inventory():
    flat = decide(request("market_maker", technicals={"realized_vol": 0.3}))
    long_ = decide(
        request("market_maker", technicals={"realized_vol": 0.3}, position_qty=100.0)
    )
    flat_bid = next(p for p in orders(flat) if p.side == "buy").limit_price
    long_bid = next(p for p in orders(long_) if p.side == "buy").limit_price
    assert long_bid < flat_bid, "holding inventory should make it bid less aggressively"


def test_market_maker_unwinds_rather_than_quoting_when_inventory_is_large():
    r = decide(
        request(
            "market_maker",
            last=100.0,
            technicals={"realized_vol": 0.3},
            position_qty=600.0,  # $60k against $100k equity
        )
    )
    placed = orders(r)
    assert len(placed) == 1
    assert placed[0].side == "sell"
    assert placed[0].order_type == "market"
    assert "too much" in r.reasoning.thesis


def test_market_maker_stops_bidding_once_it_is_leaning_long():
    r = decide(
        request("market_maker", last=100.0, technicals={"realized_vol": 0.3}, position_qty=300.0)
    )
    sides = {p.side for p in orders(r)}
    assert "buy" not in sides, "it should not add to an already-long book"
    assert "sell" in sides


# --- event contracts -------------------------------------------------------


def _event_request(**kwargs):
    return request(
        "event_binary",
        symbol="KXPRES-24",
        asset_class="event",
        settlement="binary",
        expiry=1_800_000_000_000_000_000,
        **kwargs,
    )


def test_event_agent_buys_when_it_believes_the_market_underprices_the_outcome():
    # Price drifting up from 0.30 to 0.60 gives the deterministic estimator a
    # positive drift, so its estimate sits above the ask.
    history = [
        {"ts": i, "open": p, "high": p, "low": p, "close": p, "volume": 100.0}
        for i, p in enumerate([0.30, 0.31, 0.32, 0.45, 0.55, 0.60])
    ]
    r = decide(_event_request(last=0.60, spread_frac=0.02, history=history))
    placed = orders(r)
    assert placed, f"expected a trade, got {r.reasoning.thesis}"
    assert placed[0].side == "buy"
    assert "market says" in r.reasoning.thesis


def test_event_agent_holds_when_it_agrees_with_the_market():
    flat = [
        {"ts": i, "open": 0.50, "high": 0.50, "low": 0.50, "close": 0.50, "volume": 100.0}
        for i in range(10)
    ]
    r = decide(_event_request(last=0.50, history=flat))
    assert orders(r) == []


def test_event_agent_stakes_a_fraction_of_kelly_not_the_whole_account():
    history = [
        {"ts": i, "open": p, "high": p, "low": p, "close": p, "volume": 100.0}
        for i, p in enumerate([0.20, 0.22, 0.25, 0.45, 0.55, 0.60])
    ]
    r = decide(_event_request(last=0.60, spread_frac=0.02, history=history))
    placed = orders(r)
    assert placed
    stake = placed[0].qty * 0.61
    assert stake < 100_000 * 0.16, f"staked {stake}, which is more than the 15% cap"


# --- properties every agent must satisfy -----------------------------------


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker", "event_binary"])
def test_no_agent_trades_a_closed_market(strategy):
    r = decide(
        request(
            strategy,
            is_open=False,
            technicals={"momentum": 0.10, "zscore": -3.0, "realized_vol": 0.3},
        )
    )
    assert orders(r) == [], f"{strategy} tried to trade a closed market"


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker", "event_binary"])
def test_no_agent_exceeds_its_order_notional_limit(strategy):
    r = decide(
        request(
            strategy,
            last=100.0,
            technicals={"momentum": 0.20, "zscore": -4.0, "realized_vol": 0.3},
            limits={"max_order_notional": 1_000.0},
        )
    )
    for o in orders(r):
        assert o.qty * 100.0 <= 1_000.0 * 1.01, f"{strategy} sized past its own limit"


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker", "event_binary"])
def test_every_agent_explains_itself_even_when_it_does_nothing(strategy):
    r = decide(request(strategy, technicals={}))
    assert r.reasoning.thesis, f"{strategy} produced no thesis"
    assert r.reasoning.explanation, f"{strategy} produced no explanation"
    assert r.reasoning.decided_by, f"{strategy} did not say which node decided"
    assert r.actions, f"{strategy} returned no actions at all, not even a hold"


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker", "event_binary"])
def test_every_agent_survives_an_empty_market(strategy):
    # No instruments, no quotes, no technicals: the platform should get a hold,
    # not an exception.
    from arena_agents.contract import DecisionRequest

    r = decide(DecisionRequest(strategy=strategy, agent_name="empty"))
    assert r.error is None, f"{strategy} raised on an empty bundle: {r.error}"
    assert orders(r) == []


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker", "event_binary"])
def test_no_agent_calls_an_llm_when_it_is_not_budgeted(strategy):
    r = decide(request(strategy, allow_llm=False, technicals={"momentum": 0.05, "zscore": -3.0}))
    assert r.reasoning.used_llm is False
    assert r.reasoning.model is None


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker"])
def test_exits_are_chunked_to_respect_the_per_order_cap(strategy):
    # A large position must be unwound in clips. The per-order cap is a
    # fat-finger guard and applies to closing orders too, so an agent that
    # exits in one block just gets rejected and stays in the position.
    r = decide(
        request(
            strategy,
            last=100.0,
            position_qty=900.0,  # $90k held
            technicals={"momentum": -0.05, "trend_strength": -0.02, "zscore": 0.0, "realized_vol": 0.3},
            limits={"max_order_notional": 10_000.0, "max_position_notional": 100_000.0},
        )
    )
    for o in orders(r):
        assert o.qty * 100.0 <= 10_000.0 * 1.01, f"{strategy} tried to exit $%.0f at once" % (o.qty * 100)


def test_momentum_says_it_is_riding_a_trend_rather_than_seeing_none():
    # A hold because the agent is already positioned is a different state from
    # a hold because there is no signal, and the reasoning feed should say so.
    r = decide(
        request("momentum", technicals={"momentum": 0.26, "trend_strength": 0.05}, position_qty=5.0)
    )
    assert orders(r) == []
    assert "already holding" in r.reasoning.thesis, r.reasoning.thesis


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker", "event_binary"])
def test_no_agent_tries_to_short_an_instrument_that_forbids_it(strategy):
    # Shortability is per-instrument and independent of the agent's own
    # allow_short limit: a Kalshi YES contract cannot be shorted at all. Before
    # this was in the bundle, the market maker quoted two sides on an event
    # contract and had every ask rejected on every single tick.
    r = decide(
        request(
            strategy,
            symbol="KXEVENT-26",
            asset_class="event",
            settlement="binary",
            last=0.40,
            allow_short=True,
            technicals={"momentum": -0.20, "zscore": 3.5, "realized_vol": 0.2},
        )
    )
    for o in orders(r):
        assert o.side != "sell", f"{strategy} tried to short a non-shortable instrument"


# --- the LLM review layer can veto every strategy ---------------------------


def _verdict(action, size_multiplier=1.0):
    from arena_agents.llm import Verdict

    return Verdict(
        action=action,
        size_multiplier=size_multiplier,
        thesis="reviewed",
        explanation="reviewed",
        confidence=0.5,
    )


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker", "event_binary"])
def test_the_llm_can_veto_any_strategy(strategy, monkeypatch):
    # This shipped broken for the market maker. Two-sided strategies express
    # themselves as a list of quotes rather than one proposal, and the verdict
    # only reached the proposal — so the model said "skip quotes, the spread is
    # below costs" and the quotes went out anyway.
    import arena_agents.graphs.base as base

    monkeypatch.setattr(base, "consult", lambda **kwargs: _verdict("hold"))

    if strategy == "event_binary":
        # An event agent only reaches the review layer when it has found an
        # edge, so the fixture has to give it one: a probability drifting up
        # from 0.20 to 0.60 puts its estimate above the ask.
        history = [
            {"ts": i, "open": p, "high": p, "low": p, "close": p, "volume": 100.0}
            for i, p in enumerate([0.20, 0.22, 0.25, 0.45, 0.55, 0.60])
        ]
        req = request(
            "event_binary",
            allow_llm=True,
            symbol="KXEVENT-26",
            asset_class="event",
            settlement="binary",
            last=0.60,
            spread_frac=0.02,
            history=history,
        )
    else:
        req = request(
            strategy,
            allow_llm=True,
            last=100.0,
            technicals={"momentum": 0.10, "trend_strength": 0.03, "zscore": -3.0, "realized_vol": 0.3},
        )

    r = decide(req)
    assert r.reasoning.used_llm is True, f"{strategy} never reached the review layer"
    assert orders(r) == [], f"the LLM's veto did not stop {strategy}"


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker"])
def test_the_llm_can_resize_any_strategy(strategy, monkeypatch):
    import arena_agents.graphs.base as base

    def sized(multiplier):
        return lambda **kwargs: _verdict("buy" if strategy != "market_maker" else "buy", multiplier)

    build = lambda: request(
        strategy,
        allow_llm=True,
        last=100.0,
        technicals={"momentum": 0.10, "trend_strength": 0.03, "zscore": -3.0, "realized_vol": 0.3},
    )

    monkeypatch.setattr(base, "consult", sized(1.0))
    full = sum(o.qty for o in orders(decide(build())))

    monkeypatch.setattr(base, "consult", sized(0.5))
    half = sum(o.qty for o in orders(decide(build())))

    assert full > 0, f"{strategy} placed nothing to resize"
    assert half < full, f"the LLM's size cut did not reach {strategy}: {half} vs {full}"


# A market maker quotes on any open market, so it is never in the quiet branch.
@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "event_binary"])
def test_a_quiet_agent_says_what_it_is_waiting_for(strategy):
    # "No actionable signal — conditions did not meet this strategy's entry
    # criteria" is accurate and tells a visitor nothing. The live feed is the
    # panel people actually read, so a hold has to explain itself in the same
    # plain terms a trade does.
    r = decide(request(strategy, technicals={}))
    assert orders(r) == []
    assert "waiting for" in r.reasoning.explanation.lower(), r.reasoning.explanation
    assert "criteria" not in r.reasoning.explanation.lower()
    assert "actionable" not in r.reasoning.thesis.lower()


@pytest.mark.parametrize("strategy", ["momentum", "contrarian", "market_maker", "event_binary"])
def test_no_agent_explains_itself_in_jargon(strategy):
    # The live feed is the panel visitors read. "1.42 sigma", "book imbalance"
    # and "inventory frac" are precise and unreadable; the numbers belong in the
    # signals payload, which the UI renders separately.
    r = decide(
        request(
            strategy,
            technicals={"momentum": 0.06, "trend_strength": 0.02, "zscore": -2.4, "realized_vol": 0.3},
        )
    )
    prose = f"{r.reasoning.thesis} {r.reasoning.explanation}".lower()
    for jargon in ("sigma", "imbalance", "inventory frac", "noise band", "actionable", "criteria"):
        assert jargon not in prose, f"{strategy} said {jargon!r}: {prose}"
