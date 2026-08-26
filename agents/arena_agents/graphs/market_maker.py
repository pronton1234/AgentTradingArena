"""Market maker: quote both sides, earn the spread, stay near flat.

Graph shape:

    observe_book -> assess_inventory -> (inventory ok?) -> compute_quotes
                            |                                    |
                            +-------> flatten_inventory -----> check_risk
                                                                 |
                              reflect <- explain <- decide <- consult_llm

The branch is the whole personality. A market maker has two distinct modes —
quoting and unwinding — and which one it is in is a property of its inventory,
not of the price. Momentum and contrarian agents have no equivalent: they are
always in the same mode and only the direction changes.

This agent also emits *two* orders per tick rather than one, and cancels its
previous quotes first. A maker that leaves stale quotes resting is not quoting,
it is accumulating: every price move fills the side it left behind.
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

# Inventory above this fraction of equity means unwinding rather than quoting.
MAX_INVENTORY_FRAC = 0.35
# Quote wider than the prevailing touch. Sitting at the touch means only being
# filled when the market moves through you, which is the pure adverse-selection
# case and loses money by construction.
MIN_EDGE_FRAC = 0.002
QUOTE_FRACTION = 0.06


def observe_book(state: AgentState) -> AgentState:
    """Pick the calmest open market — volatility is a market maker's enemy."""
    request = state["request"]
    ctx = state["ctx"]

    best_symbol, best_vol, best_tech = "", float("inf"), None
    for symbol in open_market_symbols(request):
        # Two-sided quoting requires being able to go short. On an instrument
        # that forbids it, every ask is rejected and the "market maker" is just
        # a buyer with extra steps.
        if not can_short(request, symbol):
            continue
        tech = ctx.technicals(symbol)
        if tech is None:
            continue
        vol = tech.realized_vol if tech.realized_vol is not None else 1.0
        if vol < best_vol:
            best_symbol, best_vol, best_tech = symbol, vol, tech

    if not best_symbol:
        return {**state, "symbol": "", "signals": {}}

    quote = ctx.quote(best_symbol)
    book = ctx.book(best_symbol, 5)
    bid_depth = sum(s.qty for s in book.bids) if book else 0.0
    ask_depth = sum(s.qty for s in book.asks) if book else 0.0

    return {
        **state,
        "symbol": best_symbol,
        "signals": {
            "realized_vol": best_tech.realized_vol if best_tech else None,
            "spread_frac": quote.spread_frac if quote else 0.0,
            "mid": quote.mid if quote else 0.0,
            "bid_depth": bid_depth,
            "ask_depth": ask_depth,
            # Which way the resting interest leans. A book that is heavily
            # bid tends to trade up, so a maker should skew its quotes.
            "book_imbalance": (
                (bid_depth - ask_depth) / (bid_depth + ask_depth)
                if (bid_depth + ask_depth) > 0
                else 0.0
            ),
            "position": held_qty(state, best_symbol),
        },
    }


def assess_inventory(state: AgentState) -> AgentState:
    symbol = state.get("symbol", "")
    if not symbol:
        return {**state, "proposal": {"action": "hold", "qty": 0.0}}

    signals = state["signals"]
    equity = state["request"].portfolio.equity
    mid = signals.get("mid") or 0.0
    position = signals.get("position") or 0.0
    inventory_frac = (position * mid / equity) if equity > 0 else 0.0

    return {
        **state,
        "signals": {**signals, "inventory_frac": inventory_frac},
        # Cancel last tick's quotes before doing anything else.
        "cancel_ids": [
            o["order_id"] for o in state["ctx"].open_orders() if o["symbol"] == symbol
        ],
    }


def route_inventory(state: AgentState) -> str:
    if not state.get("symbol"):
        return "skip"
    frac = state.get("signals", {}).get("inventory_frac", 0.0)
    return "flatten" if abs(frac) > MAX_INVENTORY_FRAC else "quote"


def compute_quotes(state: AgentState) -> AgentState:
    """Post a two-sided quote, skewed against inventory and book imbalance."""
    symbol = state["symbol"]
    signals = state["signals"]
    mid = signals.get("mid") or 0.0
    if mid <= 0:
        return {**state, "proposal": {"action": "hold", "qty": 0.0}}

    inventory_frac = signals.get("inventory_frac", 0.0)
    imbalance = signals.get("book_imbalance", 0.0)
    market_half = (signals.get("spread_frac") or 0.0) / 2

    # Edge is at least MIN_EDGE_FRAC and at least half again the prevailing
    # spread, so the quote is genuinely outside the touch.
    edge = max(MIN_EDGE_FRAC, market_half * 1.5)

    # Skew the whole quote down when long (encouraging sells, discouraging buys)
    # and up when short. Book imbalance nudges the same way.
    skew = (-inventory_frac * 1.5 + imbalance * 0.3) * edge

    bid = mid * (1 - edge + skew)
    ask = mid * (1 + edge + skew)
    size = size_within_limits(state, symbol, QUOTE_FRACTION)

    quotes = []
    if size > 0 and bid > 0:
        # Stop adding to a side once inventory leans that way; keep quoting the
        # side that flattens it.
        if inventory_frac < MAX_INVENTORY_FRAC * 0.7:
            quotes.append(
                {"side": "buy", "qty": size, "order_type": "limit", "limit_price": bid}
            )
        if inventory_frac > -MAX_INVENTORY_FRAC * 0.7:
            quotes.append(
                {"side": "sell", "qty": size, "order_type": "limit", "limit_price": ask}
            )

    return {
        **state,
        "quotes": quotes,
        "proposal": {"action": "quote", "qty": size},
        "thesis": f"offering to buy {symbol} at {bid:,.2f} and sell at {ask:,.2f}",
        "explanation": (
            f"Making {edge:.2%} on each round trip if both sides fill. "
            + (
                "Holding nothing, so both prices sit evenly around the market."
                if abs(inventory_frac) < 0.02
                else (
                    f"Already {'long' if inventory_frac > 0 else 'short'} "
                    f"{abs(inventory_frac):.0%} of the account, so both prices are shaded "
                    f"{'down' if inventory_frac > 0 else 'up'} to work back toward flat."
                )
            )
        ),
        "confidence": 0.55,
    }


def flatten_inventory(state: AgentState) -> AgentState:
    """Unwind rather than quote. Inventory is the risk, not the spread."""
    symbol = state["symbol"]
    signals = state["signals"]
    position = signals.get("position") or 0.0
    inventory_frac = signals.get("inventory_frac", 0.0)

    # Unwind roughly half at a time: dumping the whole position pays impact on
    # the entire size at once, which is exactly what the fill kernel punishes.
    qty = cap_exit_qty(state, symbol, abs(position) * 0.5)
    return {
        **state,
        "quotes": [],
        "proposal": {
            "action": "sell" if position > 0 else "buy",
            "qty": qty,
            "order_type": "market",
        },
        "thesis": f"holding too much {symbol}, selling half of it back",
        "explanation": (
            f"Ended up {abs(inventory_frac):.0%} of the account in one position, which is more "
            "than this strategy is meant to carry. Selling half rather than quoting again: "
            "the job is to stay flat, not to be right about direction."
        ),
        "confidence": 0.65,
        "note": f"{symbol}: inventory reached {inventory_frac:+.1%}; widen quotes sooner.",
    }


def check_risk(state: AgentState) -> AgentState:
    """Drop any quote leg the limits cannot support."""
    quotes = [q for q in (state.get("quotes") or []) if float(q.get("qty", 0)) > 0]

    symbol = state.get("symbol", "")
    if not can_short(state["request"], symbol):
        position = held_qty(state, symbol)
        kept = []
        for q in quotes:
            if q["side"] == "sell" and q["qty"] > max(0.0, position):
                continue
            kept.append(q)
        quotes = kept

    proposal = dict(state.get("proposal", {}))
    if not quotes and proposal.get("action") == "quote":
        proposal = {"action": "hold", "qty": 0.0}

    return {**state, "quotes": quotes, "proposal": proposal}


def build():
    g = StateGraph(AgentState)
    g.add_node("observe_book", observe_book)
    g.add_node("assess_inventory", assess_inventory)
    g.add_node("compute_quotes", compute_quotes)
    g.add_node("flatten_inventory", flatten_inventory)
    g.add_node("check_risk", check_risk)
    g.add_node("consult_llm", consult_llm)
    g.add_node("decide_action", decide_action)
    g.add_node("explain_reasoning", explain)
    g.add_node("reflect", reflect)

    g.add_edge(START, "observe_book")
    g.add_edge("observe_book", "assess_inventory")
    g.add_conditional_edges(
        "assess_inventory",
        route_inventory,
        {
            "quote": "compute_quotes",
            "flatten": "flatten_inventory",
            "skip": "explain_reasoning",
        },
    )
    g.add_edge("compute_quotes", "check_risk")
    g.add_edge("flatten_inventory", "check_risk")
    g.add_edge("check_risk", "consult_llm")
    g.add_edge("consult_llm", "decide_action")
    g.add_edge("decide_action", "explain_reasoning")
    g.add_edge("explain_reasoning", "reflect")
    g.add_edge("reflect", END)
    return g.compile()
