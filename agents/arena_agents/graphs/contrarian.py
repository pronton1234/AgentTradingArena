"""Contrarian: fade extremes, expect reversion.

Graph shape:

    observe_market -> measure_deviation -> (stretched?) -> size_conviction
                              |                                  |
                              +---> check_exit ---> explain <-- check_risk
                                                       |          |
                                                    reflect <-- consult_llm

Two things distinguish this from momentum structurally. First, `measure_deviation`
routes to a *separate exit path* — a contrarian's exit condition is reversion to
the mean, which is a different question from its entry condition, whereas momentum
uses one signal for both. Second, `size_conviction` is its own node: conviction
scales with how stretched the market is, so sizing is a real decision rather than
a constant.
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

# Below two sigma a "dislocation" is just ordinary variance.
ENTRY_SIGMA = 1.8
# Take the trade off once it is most of the way back, rather than waiting for a
# perfect mean touch that often does not arrive.
EXIT_SIGMA = 0.4
# A market whose realised volatility has exploded is repricing, not dislocating.
# This is the difference between mean reversion and catching a falling knife.
MAX_VOL_RATIO = 2.5


def observe_market(state: AgentState) -> AgentState:
    """Find the most stretched instrument."""
    request = state["request"]
    ctx = state["ctx"]

    best_symbol, best_score, best_tech = "", 0.0, None
    for symbol in open_market_symbols(request):
        tech = ctx.technicals(symbol)
        if tech is None or tech.zscore is None:
            continue
        if abs(tech.zscore) > best_score:
            best_symbol, best_score, best_tech = symbol, abs(tech.zscore), tech

    if not best_symbol or best_tech is None:
        return {**state, "symbol": "", "signals": {}}

    return {
        **state,
        "symbol": best_symbol,
        "signals": {
            "zscore": best_tech.zscore,
            "rsi": best_tech.rsi,
            "realized_vol": best_tech.realized_vol,
            "atr": best_tech.atr,
            "bollinger_upper": best_tech.bollinger_upper,
            "bollinger_lower": best_tech.bollinger_lower,
            "position": held_qty(state, best_symbol),
        },
    }


def measure_deviation(state: AgentState) -> AgentState:
    """Classify the current state: stretched, reverted, or neither."""
    symbol = state.get("symbol", "")
    signals = state.get("signals", {})
    if not symbol:
        return {**state, "proposal": {"action": "hold", "qty": 0.0}}

    z = signals.get("zscore") or 0.0
    position = signals.get("position") or 0.0
    vol = signals.get("realized_vol")

    # A regime change disguised as a dislocation is the failure mode that ruins
    # mean-reversion strategies, so check for it before anything else.
    notes = state["request"].strategy_notes
    recent_failures = sum(1 for n in notes[-6:] if n.tag == "failed")
    volatile = vol is not None and vol > MAX_VOL_RATIO

    return {
        **state,
        "signals": {
            **signals,
            "recent_failures": recent_failures,
            "volatile_regime": volatile,
        },
    }


def route_deviation(state: AgentState) -> str:
    signals = state.get("signals", {})
    z = signals.get("zscore") or 0.0
    position = signals.get("position") or 0.0

    if position != 0.0:
        return "exit"
    if signals.get("volatile_regime"):
        return "skip"
    if abs(z) >= ENTRY_SIGMA:
        return "enter"
    return "skip"


def check_exit(state: AgentState) -> AgentState:
    """Close once the dislocation has closed — or refuses to."""
    symbol = state["symbol"]
    signals = state["signals"]
    z = signals.get("zscore") or 0.0
    position = signals.get("position") or 0.0

    reverted = (position > 0 and z >= -EXIT_SIGMA) or (position < 0 and z <= EXIT_SIGMA)
    if reverted:
        return {
            **state,
            "proposal": {
                "action": "sell" if position > 0 else "buy",
                "qty": cap_exit_qty(state, symbol, abs(position)),
                "order_type": "market",
            },
            "thesis": f"{symbol} has come back to normal",
            "explanation": (
                "The gap I was betting against has closed. Taking the profit rather than "
                "waiting for a perfect finish."
            ),
            "confidence": 0.7,
        }

    # Still stretched the wrong way: this is where a mean-reversion strategy
    # either holds its nerve or admits it was wrong.
    stretched_further = (position > 0 and z < -ENTRY_SIGMA * 1.5) or (
        position < 0 and z > ENTRY_SIGMA * 1.5
    )
    if stretched_further:
        return {
            **state,
            "proposal": {
                "action": "sell" if position > 0 else "buy",
                "qty": cap_exit_qty(state, symbol, abs(position)),
                "order_type": "market",
            },
            "thesis": f"{symbol} kept going the wrong way",
            "explanation": (
                "It moved well past where I bet against it. That is a genuine repricing, not "
                "an overreaction — cutting the loss rather than doubling down."
            ),
            "confidence": 0.5,
            "note": f"{symbol}: faded {z:+.2f} sigma and it extended. Widen the entry threshold.",
        }

    return {
        **state,
        "proposal": {"action": "hold", "qty": 0.0},
        "thesis": f"still waiting for {symbol} to come back",
        "explanation": "Holding the bet; the bounce has not happened yet.",
        "confidence": 0.4,
    }


def size_conviction(state: AgentState) -> AgentState:
    """Scale the position with how stretched the market is.

    A three-sigma dislocation deserves more capital than a two-sigma one, and
    the recent record of this strategy should temper both. A run of failed
    fades means the regime is not cooperating, whatever this tick's z-score says.
    """
    symbol = state["symbol"]
    signals = state["signals"]
    z = signals.get("zscore") or 0.0
    failures = signals.get("recent_failures", 0)

    conviction = min(1.0, (abs(z) - ENTRY_SIGMA) / 2.0 + 0.4)
    # Each recent failure removes a quarter of the size, floored at a tenth.
    conviction *= max(0.1, 1.0 - 0.25 * failures)
    fraction = 0.30 * conviction

    side = "buy" if z < 0 else "sell"
    if side == "sell" and not can_short(state["request"], symbol):
        return {
            **state,
            "proposal": {"action": "hold", "qty": 0.0},
            "thesis": f"{symbol} is {z:+.2f} sigma rich but I cannot short it",
            "explanation": "The fade would require a short position, which is not permitted here.",
            "confidence": 0.2,
        }

    direction = "below" if z < 0 else "above"
    return {
        **state,
        "signals": {**signals, "conviction": conviction},
        "proposal": {
            "action": side,
            "qty": size_within_limits(state, symbol, fraction),
            "order_type": "market",
        },
        "thesis": (
            f"{symbol} looks unusually "
            + ("cheap" if z < 0 else "expensive")
            + " right now"
        ),
        "explanation": (
            f"It has moved {abs(z):.1f} standard deviations {direction} its recent average — "
            f"far enough to be worth betting on a bounce back. Sizing at {conviction:.0%} of "
            "the usual"
            + (f", trimmed because the last {failures} bets like this went wrong." if failures else ".")
        ),
        "confidence": min(0.85, 0.4 + conviction * 0.4),
    }


def check_risk(state: AgentState) -> AgentState:
    proposal = dict(state.get("proposal", {}))
    if float(proposal.get("qty", 0.0) or 0.0) <= 0 and proposal.get("action") != "hold":
        proposal["action"] = "hold"
        proposal["qty"] = 0.0
    return {**state, "proposal": proposal}


def build():
    g = StateGraph(AgentState)
    g.add_node("observe_market", observe_market)
    g.add_node("measure_deviation", measure_deviation)
    g.add_node("check_exit", check_exit)
    g.add_node("size_conviction", size_conviction)
    g.add_node("check_risk", check_risk)
    g.add_node("consult_llm", consult_llm)
    g.add_node("decide_action", decide_action)
    g.add_node("explain_reasoning", explain)
    g.add_node("reflect", reflect)

    g.add_edge(START, "observe_market")
    g.add_edge("observe_market", "measure_deviation")
    g.add_conditional_edges(
        "measure_deviation",
        route_deviation,
        {
            "enter": "size_conviction",
            "exit": "check_exit",
            "skip": "explain_reasoning",
        },
    )
    g.add_edge("size_conviction", "check_risk")
    g.add_edge("check_exit", "check_risk")
    g.add_edge("check_risk", "consult_llm")
    g.add_edge("consult_llm", "decide_action")
    g.add_edge("decide_action", "explain_reasoning")
    g.add_edge("explain_reasoning", "reflect")
    g.add_edge("reflect", END)
    return g.compile()
