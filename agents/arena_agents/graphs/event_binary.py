"""Event contracts: trade probability, not price.

Graph shape:

    observe_event -> estimate_probability -> compare_to_market -> (edge?) -> size_kelly
                                                      |                        |
                                                      +-----> explain <--- check_risk
                                                                 |             |
                                                              reflect <-- consult_llm

Structurally distinct because the *quantity being reasoned about* is different.
A price agent asks "which way will this move"; a binary agent asks "what is the
true probability, and does it differ from the quoted one". That gives it two
nodes no price agent has — an estimate, and an explicit comparison of that
estimate against the market's — and a sizing rule (fractional Kelly) that only
makes sense when you have a probability rather than a direction.

Binary contracts also settle to exactly 0 or 1, so the downside of a position is
bounded and knowable in advance, which is what makes Kelly sizing tractable here
and not for a continuous instrument.
"""

from __future__ import annotations

from langgraph.graph import END, START, StateGraph

from .base import (
    AgentState,
    can_short,
    cap_exit_qty,
    consult_llm,
    decide_action,
    explain,
    held_qty,
    open_market_symbols,
    reflect,
    size_within_limits,
)

# Below this the "edge" is inside the spread and the fees.
MIN_EDGE = 0.05
# Fractional Kelly. Full Kelly is famously correct and famously unsurvivable:
# it assumes your probability estimate is exact, and an agent's never is.
KELLY_FRACTION = 0.25
# Never risk more than this share of equity on one contract, whatever Kelly says.
MAX_STAKE_FRAC = 0.15


def observe_event(state: AgentState) -> AgentState:
    """Find open binary markets and read their quoted probabilities."""
    request = state["request"]
    ctx = state["ctx"]

    candidates = []
    for symbol in open_market_symbols(request):
        market = ctx.event_market(symbol)
        if market is None:
            continue
        candidates.append(market)

    if not candidates:
        return {**state, "symbol": "", "signals": {}}

    # Prefer contracts priced away from certainty: a market at 0.02 or 0.98 has
    # little room to be wrong in a way you can profit from, and the spread there
    # eats any edge.
    market = max(candidates, key=lambda m: min(m["implied_probability"], 1 - m["implied_probability"]))
    symbol = market["symbol"]

    return {
        **state,
        "symbol": symbol,
        "signals": {
            "implied_probability": market["implied_probability"],
            "yes_bid": market["yes_bid"],
            "yes_ask": market["yes_ask"],
            "expiry": market["expiry"],
            "position": held_qty(state, symbol),
            "title": market["title"],
        },
    }


def estimate_probability(state: AgentState) -> AgentState:
    """Form an independent view of the outcome's probability.

    The deterministic estimate is deliberately weak: it anchors on the market
    and adjusts for the drift the contract's own price history shows. Without an
    LLM (or an external model) there is no real information edge on an event
    contract, and pretending otherwise would produce a strategy whose backtest
    means nothing. When the LLM layer is enabled it can revise this properly,
    which is exactly the kind of judgment it is better at than arithmetic.
    """
    symbol = state.get("symbol", "")
    if not symbol:
        return {**state, "proposal": {"action": "hold", "qty": 0.0}}

    signals = state["signals"]
    implied = signals.get("implied_probability") or 0.0
    history = state["ctx"].price_history(symbol, 20)

    drift = 0.0
    if len(history) >= 5:
        recent = sum(b.close for b in history[-3:]) / 3
        older = sum(b.close for b in history[:3]) / 3
        drift = recent - older

    # Momentum in a probability is weak evidence that it continues, damped hard.
    estimate = min(0.97, max(0.03, implied + drift * 0.3))

    return {
        **state,
        "signals": {**signals, "estimated_probability": estimate, "probability_drift": drift},
    }


def compare_to_market(state: AgentState) -> AgentState:
    """Compute the edge: our probability minus the market's price."""
    signals = state.get("signals", {})
    if not state.get("symbol"):
        return {**state, "proposal": {"action": "hold", "qty": 0.0}}

    estimate = signals.get("estimated_probability", 0.0)
    # Compare against the price actually payable, not the mid: buying YES costs
    # the ask, and an "edge" measured against mid can vanish entirely once the
    # spread is paid.
    ask = signals.get("yes_ask") or signals.get("implied_probability") or 0.0
    bid = signals.get("yes_bid") or signals.get("implied_probability") or 0.0

    buy_edge = estimate - ask
    sell_edge = bid - estimate

    return {
        **state,
        "signals": {**signals, "buy_edge": buy_edge, "sell_edge": sell_edge},
    }


def route_edge(state: AgentState) -> str:
    signals = state.get("signals", {})
    if not state.get("symbol"):
        return "skip"
    position = signals.get("position") or 0.0
    if position != 0:
        return "manage"
    if max(signals.get("buy_edge", 0.0), signals.get("sell_edge", 0.0)) >= MIN_EDGE:
        return "trade"
    return "skip"


def manage_position(state: AgentState) -> AgentState:
    """Exit when the edge that justified the position has closed."""
    symbol = state["symbol"]
    signals = state["signals"]
    position = signals.get("position") or 0.0
    estimate = signals.get("estimated_probability", 0.0)
    implied = signals.get("implied_probability", 0.0)

    edge_now = (estimate - implied) if position > 0 else (implied - estimate)
    if edge_now < MIN_EDGE * 0.4:
        return {
            **state,
            "proposal": {
                "action": "sell" if position > 0 else "buy",
                "qty": cap_exit_qty(state, symbol, abs(position)),
                "order_type": "market",
            },
            "thesis": f"{symbol} has repriced to {implied:.0%}",
            "explanation": (
                f"The market now agrees with my {estimate:.0%} estimate, so the edge "
                "is gone. Closing rather than holding to resolution for nothing."
            ),
            "confidence": 0.6,
        }

    return {
        **state,
        "proposal": {"action": "hold", "qty": 0.0},
        "thesis": f"holding {symbol} at {implied:.0%} against my {estimate:.0%}",
        "explanation": "The edge is still there; holding to resolution or reversion.",
        "confidence": 0.5,
    }


def size_kelly(state: AgentState) -> AgentState:
    """Stake a fraction of Kelly on the edge.

    For a binary contract bought at price `p` that pays 1, the Kelly fraction is
    (edge / (1 - p)) — you risk `p` to win `1 - p`. Scaled down hard, because
    Kelly assumes the probability estimate is correct.
    """
    symbol = state["symbol"]
    signals = state["signals"]
    buy_edge = signals.get("buy_edge", 0.0)
    sell_edge = signals.get("sell_edge", 0.0)

    if buy_edge >= sell_edge:
        side, edge = "buy", buy_edge
        price = signals.get("yes_ask") or 0.5
        odds = max(0.05, 1.0 - price)
    else:
        side, edge = "sell", sell_edge
        price = signals.get("yes_bid") or 0.5
        odds = max(0.05, price)

    if side == "sell" and not can_short(state["request"], symbol):
        return {
            **state,
            "proposal": {"action": "hold", "qty": 0.0},
            "thesis": f"{symbol} looks rich but I cannot sell it short",
            "explanation": "Expressing this view would need a short position, which is not permitted.",
            "confidence": 0.2,
        }

    kelly = min(MAX_STAKE_FRAC, max(0.0, edge / odds) * KELLY_FRACTION)
    estimate = signals.get("estimated_probability", 0.0)
    implied = signals.get("implied_probability", 0.0)

    return {
        **state,
        "signals": {**signals, "kelly_fraction": kelly},
        "proposal": {
            "action": side,
            "qty": size_within_limits(state, symbol, kelly),
            "order_type": "market",
        },
        "thesis": (
            f"{signals.get('title', symbol)}: market says {implied:.0%}, I say {estimate:.0%}"
        ),
        "explanation": (
            f"A {edge:.0%} edge against the price actually payable. Staking "
            f"{kelly:.1%} of equity — a quarter of Kelly, because my probability "
            "estimate is an estimate."
        ),
        "confidence": min(0.8, 0.4 + edge * 2),
    }


def check_risk(state: AgentState) -> AgentState:
    proposal = dict(state.get("proposal", {}))
    if float(proposal.get("qty", 0.0) or 0.0) <= 0 and proposal.get("action") != "hold":
        proposal = {"action": "hold", "qty": 0.0}
    return {**state, "proposal": proposal}


def build():
    g = StateGraph(AgentState)
    g.add_node("observe_event", observe_event)
    g.add_node("estimate_probability", estimate_probability)
    g.add_node("compare_to_market", compare_to_market)
    g.add_node("size_kelly", size_kelly)
    g.add_node("manage_position", manage_position)
    g.add_node("check_risk", check_risk)
    g.add_node("consult_llm", consult_llm)
    g.add_node("decide_action", decide_action)
    g.add_node("explain_reasoning", explain)
    g.add_node("reflect", reflect)

    g.add_edge(START, "observe_event")
    g.add_edge("observe_event", "estimate_probability")
    g.add_edge("estimate_probability", "compare_to_market")
    g.add_conditional_edges(
        "compare_to_market",
        route_edge,
        {
            "trade": "size_kelly",
            "manage": "manage_position",
            "skip": "explain_reasoning",
        },
    )
    g.add_edge("size_kelly", "check_risk")
    g.add_edge("manage_position", "check_risk")
    g.add_edge("check_risk", "consult_llm")
    g.add_edge("consult_llm", "decide_action")
    g.add_edge("decide_action", "explain_reasoning")
    g.add_edge("explain_reasoning", "reflect")
    g.add_edge("reflect", END)
    return g.compile()
