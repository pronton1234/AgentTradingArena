"""Momentum: buy strength, sell weakness.

Graph shape:

    observe_market -> form_thesis -> (signal?) -> check_risk -> consult_llm
                                        |                          |
                                        +-------> explain <--------+
                                                     |
                                                  reflect

The conditional edge after `form_thesis` is the shape that matters: with no
signal the agent short-circuits straight to explaining itself, and never spends
an LLM call or a risk computation on a tick where it was never going to trade.
Over a long session that is most ticks.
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

# A trend has to be worth paying the spread for. Below this the signal is noise
# and the round trip is a guaranteed loss to costs.
ENTRY_MOMENTUM = 0.008
EXIT_MOMENTUM = 0.0


def observe_market(state: AgentState) -> AgentState:
    """Pick the instrument with the strongest trend among those open."""
    request = state["request"]
    ctx = state["ctx"]

    best_symbol, best_score, best_tech = "", float("-inf"), None
    for symbol in open_market_symbols(request):
        tech = ctx.technicals(symbol)
        if tech is None or tech.momentum is None:
            continue
        # Rank by momentum, but only among instruments whose moving averages
        # have actually formed — an unformed trend is not a weak trend, it is an
        # unknown one.
        score = abs(tech.momentum)
        if score > best_score:
            best_symbol, best_score, best_tech = symbol, score, tech

    if not best_symbol or best_tech is None:
        return {**state, "symbol": "", "signals": {}}

    return {
        **state,
        "symbol": best_symbol,
        "signals": {
            "momentum": best_tech.momentum,
            "trend_strength": best_tech.trend_strength,
            "rsi": best_tech.rsi,
            "realized_vol": best_tech.realized_vol,
            "position": held_qty(state, best_symbol),
        },
    }


def form_thesis(state: AgentState) -> AgentState:
    """Decide whether trend and momentum agree enough to act."""
    symbol = state.get("symbol", "")
    signals = state.get("signals", {})
    if not symbol:
        return {**state, "proposal": {"action": "hold", "qty": 0.0}}

    momentum = signals.get("momentum") or 0.0
    trend = signals.get("trend_strength")
    position = signals.get("position") or 0.0
    rsi = signals.get("rsi")

    # Exit first: a position whose reason has evaporated should be closed before
    # any thought is given to opening a new one.
    if position > 0 and (momentum < EXIT_MOMENTUM or (trend is not None and trend < 0)):
        return {
            **state,
            "proposal": {
                "action": "sell",
                "qty": cap_exit_qty(state, symbol, abs(position)),
                "order_type": "market",
            },
            "thesis": f"{symbol} has stopped climbing",
            "explanation": (
                "The rise that justified this position has turned. Selling out rather than "
                "hoping it resumes."
            ),
            "confidence": 0.6,
        }
    if position < 0 and (momentum > -EXIT_MOMENTUM or (trend is not None and trend > 0)):
        return {
            **state,
            "proposal": {
                "action": "buy",
                "qty": cap_exit_qty(state, symbol, abs(position)),
                "order_type": "market",
            },
            "thesis": f"{symbol} has stopped falling",
            "explanation": "Buying back the short; the slide that justified it is over.",
            "confidence": 0.6,
        }

    trend_agrees = trend is None or trend > 0
    if momentum > ENTRY_MOMENTUM and trend_agrees and position <= 0:
        # An already-overbought market is a worse entry, so conviction scales
        # down as RSI climbs rather than being a hard cutoff.
        overbought = 0.5 if (rsi is not None and rsi > 75) else 1.0
        return {
            **state,
            "proposal": {
                "action": "buy",
                "qty": size_within_limits(state, symbol, 0.30 * overbought),
                "order_type": "market",
            },
            "thesis": f"{symbol} is climbing — up {momentum:+.1%} lately",
            "explanation": (
                f"Up {momentum:+.1%} over the recent window and the short-term average has "
                "crossed above the long-term one. Buying into that and holding until it turns."
            ),
            "confidence": 0.5 + min(0.3, abs(momentum) * 5),
        }

    down_agrees = trend is None or trend < 0
    if momentum < -ENTRY_MOMENTUM and down_agrees and position >= 0 and can_short(state["request"], symbol):
        oversold = 0.5 if (rsi is not None and rsi < 25) else 1.0
        return {
            **state,
            "proposal": {
                "action": "sell",
                "qty": size_within_limits(state, symbol, 0.25 * oversold),
                "order_type": "market",
            },
            "thesis": f"{symbol} is falling — down {abs(momentum):.1%} lately",
            "explanation": (
                f"Down {abs(momentum):.1%} over the recent window with both averages turning "
                "over. Betting it keeps falling."
            ),
            "confidence": 0.5 + min(0.3, abs(momentum) * 5),
        }

    # Distinguish "nothing to do because there is no signal" from "nothing to do
    # because I already acted on it". Both are holds, but they are different
    # states, and a reasoning feed that conflates them is misleading.
    if position != 0.0 and abs(momentum) > ENTRY_MOMENTUM:
        return {
            **state,
            "proposal": {"action": "hold", "qty": 0.0},
            "thesis": f"already holding {symbol} while it runs",
            "explanation": (
                "Positioned the right way already. Buying more here would just raise the "
                "average price paid."
            ),
            "confidence": 0.45,
        }

    return {
        **state,
        "proposal": {"action": "hold", "qty": 0.0},
        "thesis": f"{symbol} is drifting, not trending",
        "explanation": "The recent move is small enough to be noise. Waiting for a real one.",
        "confidence": 0.2,
    }


def has_signal(state: AgentState) -> str:
    """Short-circuit ticks where nothing is going to happen."""
    return "act" if state.get("proposal", {}).get("action") in ("buy", "sell") else "skip"


def check_risk(state: AgentState) -> AgentState:
    """Final sanity pass before the proposal reaches the LLM or the platform."""
    proposal = dict(state.get("proposal", {}))
    symbol = state.get("symbol", "")
    qty = float(proposal.get("qty", 0.0) or 0.0)

    if qty <= 0:
        proposal["action"] = "hold"
        proposal["qty"] = 0.0
        return {
            **state,
            "proposal": proposal,
            "explanation": (
                state.get("explanation", "")
                + " Sized to zero by the risk limits, so no order this tick."
            ).strip(),
        }

    limits = state["request"].risk_limits
    if proposal["action"] == "sell" and not limits.allow_short:
        position = held_qty(state, symbol)
        if position <= 0:
            proposal["action"] = "hold"
            proposal["qty"] = 0.0
        else:
            proposal["qty"] = min(qty, position)

    return {**state, "proposal": proposal}


def build():
    g = StateGraph(AgentState)
    g.add_node("observe_market", observe_market)
    g.add_node("form_thesis", form_thesis)
    g.add_node("check_risk", check_risk)
    g.add_node("consult_llm", consult_llm)
    g.add_node("decide_action", decide_action)
    g.add_node("explain_reasoning", explain)
    g.add_node("reflect", reflect)

    g.add_edge(START, "observe_market")
    g.add_edge("observe_market", "form_thesis")
    g.add_conditional_edges(
        "form_thesis",
        has_signal,
        {"act": "check_risk", "skip": "explain_reasoning"},
    )
    g.add_edge("check_risk", "consult_llm")
    g.add_edge("consult_llm", "decide_action")
    g.add_edge("decide_action", "explain_reasoning")
    g.add_edge("explain_reasoning", "reflect")
    g.add_edge("reflect", END)
    return g.compile()
