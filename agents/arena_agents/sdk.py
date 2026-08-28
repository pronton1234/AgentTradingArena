"""The surface a generated agent writes against.

Everything a user's agent can touch lives here, deliberately. Generated code
importing our internals would couple every future refactor to whatever a
language model wrote last week; a curated module means the internals can move
and old agents keep running.

It is also what makes generation reliable. A model writing against a small,
documented vocabulary produces working code far more often than one writing
against a whole package — so this is as much a prompt-engineering decision as
an architectural one.

Everything here is pure: reading market state and returning intent. Nothing in
this module places an order, calls the network, or touches a file. An agent's
`decide` returns what it *wants*; the platform decides what actually happens.
"""

from __future__ import annotations

from typing import Any, Literal, TypedDict

from langgraph.graph import END, START, StateGraph

from .contract import DecisionRequest

__all__ = [
    "AgentState",
    "StateGraph",
    "START",
    "END",
    "quote",
    "technicals",
    "history",
    "book",
    "position",
    "portfolio",
    "limits",
    "open_orders",
    "notes",
    "screen",
    "rank",
    "symbols",
    "is_open",
    "size_for",
    "buy",
    "sell",
    "close_position",
    "limit_buy",
    "limit_sell",
    "cancel",
    "hold",
    "note",
    "say",
    "ask_model",
]


class AgentState(TypedDict, total=False):
    """What flows between the nodes of your graph.

    `request` is the market snapshot for this decision. `actions` is what you
    want to do. `thesis` and `explanation` are shown live to people watching —
    write them in plain English.
    """

    request: DecisionRequest
    actions: list[dict[str, Any]]
    thesis: str
    explanation: str
    confidence: float
    # Anything you want to carry between your own nodes.
    signals: dict[str, Any]


# --- reading the market -----------------------------------------------------


def quote(state: AgentState, symbol: str) -> dict[str, float]:
    """Current bid, ask, mid, last price, volume and spread for one market."""
    for q in state["request"].quotes:
        if q.symbol == symbol:
            return {
                "bid": q.bid, "ask": q.ask, "mid": q.mid, "last": q.last,
                "volume": q.volume, "spread_frac": q.spread_frac,
            }
    return {"bid": 0.0, "ask": 0.0, "mid": 0.0, "last": 0.0, "volume": 0.0, "spread_frac": 0.0}


def technicals(state: AgentState, symbol: str) -> dict[str, float | None]:
    """Indicators computed by the platform, so every agent sees the same numbers.

    Keys: last, sma_fast, sma_slow, ema_fast, ema_slow, rsi, atr, zscore,
    realized_vol, momentum, bollinger_upper, bollinger_lower, trend_strength.
    A value is None when there is not enough history for it yet — check before
    using it, because None is not zero.
    """
    for name, t in state["request"].technicals:
        if name == symbol:
            return t.model_dump()
    return {}


def history(state: AgentState, symbol: str, bars: int = 50) -> list[dict[str, float]]:
    """Recent OHLCV bars, oldest first.

    Bars for what you hold arrive with the decision. For anything else — a name
    off the screen you want a closer look at — they are fetched on demand, which
    is what makes choosing from hundreds of symbols possible without shipping
    hundreds of histories every tick.

    You cannot see past the moment you are deciding. The window is anchored by
    the platform, not by this call, so there is no argument here that could ask
    for tomorrow.

    Returns [] if a symbol has no cached bars, and stops answering after
    twenty-five lookups in one decision: the callback is for a shortlist, not
    for reassembling the universe one request at a time.
    """
    for name, series in state["request"].history:
        if name == symbol:
            return [b.model_dump() for b in series[-bars:]]

    # Not in the bundle. Ask the supervisor, which is outside the sandbox and is
    # the only thing that knows when "now" is.
    try:
        from arena_sandbox import modelchannel
    except ImportError:
        # Running outside a sandbox — a validation smoke run, or the test
        # suite. There is nothing to call back to, and [] is the honest answer.
        return []

    request = state["request"]
    rows = modelchannel.fetch_history(
        symbol,
        bars,
        agent_id=getattr(request, "agent_id", 0) or 0,
        session_id=getattr(request, "session_id", "") or "",
    )
    return rows[-bars:] if rows else []


def book(state: AgentState, symbol: str, depth: int = 5) -> dict[str, list]:
    """Resting buy and sell orders, best price first."""
    for b in state["request"].books:
        if b.symbol == symbol:
            return {
                "bids": [[s.price, s.qty] for s in b.bids[:depth]],
                "asks": [[s.price, s.qty] for s in b.asks[:depth]],
            }
    return {"bids": [], "asks": []}


def position(state: AgentState, symbol: str) -> float:
    """How much of this market you hold. Positive is long, negative is short."""
    for p in state["request"].portfolio.positions:
        if p.symbol == symbol:
            return p.qty
    return 0.0


def portfolio(state: AgentState) -> dict[str, float]:
    """Your cash, equity, exposure and profit so far."""
    p = state["request"].portfolio
    return {
        "cash": p.cash, "equity": p.equity, "starting_cash": p.starting_cash,
        "realized_pnl": p.realized_pnl, "unrealized_pnl": p.unrealized_pnl,
        "gross_exposure": p.gross_exposure, "net_exposure": p.net_exposure,
    }


def limits(state: AgentState) -> dict[str, Any]:
    """The risk limits the platform enforces on you.

    Orders beyond these are refused, so size within them — `size_for` does this
    for you.
    """
    return state["request"].risk_limits.model_dump()


def open_orders(state: AgentState) -> list[dict[str, Any]]:
    """Your orders that are resting and have not filled yet."""
    return [o.model_dump() for o in state["request"].open_orders]


def notes(state: AgentState) -> list[str]:
    """Notes you wrote to yourself on earlier decisions."""
    return [n.note for n in state["request"].strategy_notes]


def screen(state: AgentState, only_open: bool = True) -> list[dict[str, Any]]:
    """Every symbol in your universe, one row each.

    This is how you choose *what* to trade. A decision cannot carry three
    hundred bars for five hundred symbols, so every name gets a summary and you
    fetch history for the few worth a closer look.

    Each row has ``symbol``, ``last``, and — where enough history exists —
    ``ret_1``, ``ret_5``, ``ret_20``, ``ret_60``, ``realized_vol``, ``rsi``,
    ``atr``, ``range_pos`` (0 at the 52-week low, 1 at the high),
    ``volume_ratio`` (against its own average) and ``corr_to_universe``.

    Anything that cannot be computed yet is ``None``, not zero. A symbol listed
    last week has no sixty-bar return, and treating absence as zero is how an
    agent ends up ranking a newcomer as the worst performer in the market.

    Correlation is the one worth dwelling on: ranking on momentum alone
    reliably picks five names that are the same bet, and ``corr_to_universe``
    is what lets you notice before the drawdown does it for you.
    """
    rows = [r.model_dump() for r in state["request"].screen]
    if only_open:
        rows = [r for r in rows if r.get("is_open", True)]
    return rows


def rank(
    state: AgentState,
    by: str,
    descending: bool = True,
    limit: int = 0,
    only_open: bool = True,
) -> list[dict[str, Any]]:
    """The universe sorted by one screening field, best first.

    Sorting a hundred rows by hand is the same six lines in every agent, and the
    subtle part — that ``None`` must sink rather than sort as zero — is the part
    people get wrong. A symbol with no reading is not a symbol with a reading of
    nothing.
    """
    rows = [r for r in screen(state, only_open=only_open) if r.get(by) is not None]
    rows.sort(key=lambda r: r[by], reverse=descending)
    return rows[:limit] if limit > 0 else rows


def symbols(state: AgentState) -> list[str]:
    """Every market you are allowed to trade that is open right now."""
    allowed = set(state["request"].risk_limits.allowed_symbols)
    return [
        i.symbol
        for i in state["request"].instruments
        if i.is_open and (not allowed or i.symbol in allowed)
    ]


def is_open(state: AgentState, symbol: str) -> bool:
    """Whether this market is trading. Equities close; crypto does not."""
    return any(i.symbol == symbol and i.is_open for i in state["request"].instruments)


def can_short(state: AgentState, symbol: str) -> bool:
    """Whether you may hold a negative position in this market.

    Two separate gates: your own limits, and the instrument itself — a yes/no
    event contract cannot be shorted at all.
    """
    if not state["request"].risk_limits.allow_short:
        return False
    for i in state["request"].instruments:
        if i.symbol == symbol:
            return i.shortable
    return True


# --- sizing -----------------------------------------------------------------


def size_for(state: AgentState, symbol: str, fraction: float) -> float:
    """How many units to trade to put `fraction` of your equity into a market.

    Clamped to your risk limits and to the cash you actually have, so what comes
    back is a size that will be accepted. Returns 0.0 when there is no room —
    always check before placing the order.
    """
    request = state["request"]
    price = quote(state, symbol).get("mid") or 0.0
    if price <= 0:
        return 0.0

    caps = request.risk_limits
    notional = request.portfolio.equity * fraction
    if caps.max_order_notional > 0:
        notional = min(notional, caps.max_order_notional)
    if caps.max_position_notional > 0:
        held = abs(position(state, symbol)) * price
        notional = min(notional, max(0.0, caps.max_position_notional - held))
    if caps.max_gross_exposure > 0:
        notional = min(notional, max(0.0, caps.max_gross_exposure - request.portfolio.gross_exposure))
    notional = min(notional, request.portfolio.cash * 0.95)
    # A hair under the cap: the fill price includes spread and impact, so sizing
    # exactly to the limit rounds into a rejection.
    return max(0.0, notional * 0.98 / price)


# --- saying what you want to do ---------------------------------------------


def _order(symbol: str, side: str, qty: float, order_type: str, price: float | None) -> dict[str, Any]:
    return {
        "type": "place_order", "symbol": symbol, "side": side,
        "qty": float(qty), "order_type": order_type, "limit_price": price,
    }


def buy(symbol: str, qty: float) -> dict[str, Any]:
    """Buy at whatever the market is offering."""
    return _order(symbol, "buy", qty, "market", None)


def sell(symbol: str, qty: float) -> dict[str, Any]:
    """Sell at whatever the market is bidding."""
    return _order(symbol, "sell", qty, "market", None)


def limit_buy(symbol: str, qty: float, price: float) -> dict[str, Any]:
    """Offer to buy at `price` or better, and wait."""
    return _order(symbol, "buy", qty, "limit", price)


def limit_sell(symbol: str, qty: float, price: float) -> dict[str, Any]:
    """Offer to sell at `price` or better, and wait."""
    return _order(symbol, "sell", qty, "limit", price)


def close_position(state: AgentState, symbol: str) -> list[dict[str, Any]]:
    """Get out of this market entirely.

    Returns an empty list when you already hold nothing, so it is always safe to
    call. The size is capped to the per-order limit, so a large position closes
    over several decisions rather than being refused in one.
    """
    held = position(state, symbol)
    if held == 0:
        return []
    price = quote(state, symbol).get("mid") or 0.0
    caps = state["request"].risk_limits
    qty = abs(held)
    if caps.max_order_notional > 0 and price > 0:
        qty = min(qty, caps.max_order_notional * 0.98 / price)
    return [sell(symbol, qty) if held > 0 else buy(symbol, qty)]


def cancel(order_id: int) -> dict[str, Any]:
    """Withdraw one of your resting orders."""
    return {"type": "cancel_order", "order_id": int(order_id)}


def hold() -> dict[str, Any]:
    """Do nothing this decision, deliberately."""
    return {"type": "hold"}


def note(text: str, tag: str = "") -> dict[str, Any]:
    """Write yourself a note. You will see it on later decisions."""
    return {"type": "write_note", "note": text, "tag": tag}


def say(state: AgentState, thesis: str, explanation: str = "", confidence: float = 0.5) -> AgentState:
    """Explain yourself.

    Shown live to anyone watching, so write it for a person: what you think is
    happening and what you did about it. Avoid jargon.
    """
    return {**state, "thesis": thesis, "explanation": explanation, "confidence": confidence}


def ask_model(state: AgentState, prompt: str, max_tokens: int = 300) -> str:
    """Ask a language model a question, using the key registered with the agent.

    Costs money and takes seconds, so use it for judgment a formula cannot make
    — not for arithmetic, which it is worse at than you are. Returns an empty
    string if no model is available, so always handle that case.
    """
    from .modelbroker import ask

    return ask(state["request"], prompt, max_tokens=max_tokens)


Side = Literal["buy", "sell"]
