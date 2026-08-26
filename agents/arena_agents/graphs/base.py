"""Shared state and nodes for the agent graphs.

Personality is encoded *structurally* — different graph shapes, different
conditional edges, different nodes — rather than as one graph with a different
system prompt. A contrarian that must pass through a `measure_deviation` node
and a conviction-sizing node before it can trade behaves differently from a
momentum agent that goes straight from thesis to action, in ways a prompt change
does not reproduce. It is also far easier to see what an agent is doing when
"which node is it on" is a real question with an answer.

The nodes here are the ones every personality shares: sizing against risk
limits, the optional LLM review, turning a proposal into tool calls, and the
post-trade reflection that gives agents memory.
"""

from __future__ import annotations

from typing import Any, TypedDict

from ..contract import DecisionRequest, Hold, WriteNote
from ..llm import DEFAULT_MODELS, Verdict, consult
from ..tools import BundleContext, make_tools


class AgentState(TypedDict, total=False):
    request: DecisionRequest
    ctx: BundleContext
    # The instrument this tick's reasoning is about.
    symbol: str
    # Numeric inputs the decision rested on, surfaced in the UI next to the prose.
    signals: dict[str, Any]
    # {"action": "buy"|"sell"|"hold", "qty": float, "order_type": str,
    #  "limit_price": float | None}. Market makers emit a list under "quotes".
    proposal: dict[str, Any]
    quotes: list[dict[str, Any]]
    cancel_ids: list[int]
    thesis: str
    explanation: str
    confidence: float
    decided_by: str
    used_llm: bool
    model: str | None
    note: str


def held_qty(state: AgentState, symbol: str) -> float:
    for p in state["request"].portfolio.positions:
        if p.symbol == symbol:
            return p.qty
    return 0.0


def reference_price(state: AgentState, symbol: str) -> float:
    q = state["ctx"].quote(symbol)
    if q is None:
        return 0.0
    return q.mid or q.last


def size_within_limits(
    state: AgentState,
    symbol: str,
    equity_fraction: float,
) -> float:
    """Convert a fraction of equity into units, clamped to the published limits.

    Sizing against the limits the platform sent — rather than letting the order
    bounce off them — is the difference between an agent that trades and one
    whose every order is refused. The platform enforces them either way; this is
    just the agent doing its own arithmetic first.
    """
    req = state["request"]
    price = reference_price(state, symbol)
    if price <= 0:
        return 0.0

    limits = req.risk_limits
    notional = req.portfolio.equity * equity_fraction
    if limits.max_order_notional > 0:
        notional = min(notional, limits.max_order_notional)
    if limits.max_position_notional > 0:
        held = abs(held_qty(state, symbol)) * price
        notional = min(notional, max(0.0, limits.max_position_notional - held))
    if limits.max_gross_exposure > 0:
        headroom = max(0.0, limits.max_gross_exposure - req.portfolio.gross_exposure)
        notional = min(notional, headroom)
    # Never spend the last of the cash: the fill price includes spread, fee and
    # impact, so sizing to exactly the cash on hand rounds into a rejection.
    notional = min(notional, req.portfolio.cash * 0.95) if notional > 0 else notional

    return max(0.0, notional * 0.98 / price)


def cap_exit_qty(state: AgentState, symbol: str, qty: float) -> float:
    """Trim an exit to what the per-order notional limit allows.

    The per-order cap applies to closing orders too — it is a fat-finger guard,
    and exempting exits would let an agent evade it by first building a
    position. So a large position is unwound in clips across successive ticks
    rather than in one rejected block.
    """
    limits = state["request"].risk_limits
    price = reference_price(state, symbol)
    if limits.max_order_notional <= 0 or price <= 0:
        return qty
    return min(qty, limits.max_order_notional * 0.98 / price)


def open_market_symbols(request: DecisionRequest) -> list[str]:
    allowed = set(request.risk_limits.allowed_symbols)
    return [
        i.symbol
        for i in request.instruments
        if i.is_open and (not allowed or i.symbol in allowed)
    ]


def can_short(request: DecisionRequest, symbol: str) -> bool:
    """Whether a short position in this instrument is possible at all.

    Two independent gates: the agent's own limit, and the instrument itself.
    An agent that checks only the first will have half its orders rejected on
    every tick against an event contract, which is not a strategy — it is noise
    in the reasoning feed.
    """
    if not request.risk_limits.allow_short:
        return False
    for i in request.instruments:
        if i.symbol == symbol:
            return i.shortable
    return True


def consult_llm(state: AgentState) -> AgentState:
    """Let the model review the deterministic proposal.

    Skipped entirely when the platform did not budget an LLM call for this tick,
    or when no API key is configured. Either way the deterministic proposal
    stands, so this node can never be the reason an agent fails to act.
    """
    request = state["request"]
    if not request.allow_llm:
        return state

    strategy = request.strategy
    model_name = request.config.get("model") or DEFAULT_MODELS.get(strategy, "claude-sonnet-5")
    proposal = {
        "symbol": state.get("symbol", ""),
        "proposed_action": state.get("proposal", {}).get("action", "hold"),
        "proposed_qty": state.get("proposal", {}).get("qty", 0.0),
        "signals": state.get("signals", {}),
        "current_position": held_qty(state, state.get("symbol", "")),
        "thesis_so_far": state.get("thesis", ""),
    }

    verdict: Verdict | None = consult(
        model_name=model_name,
        agent_name=request.agent_name,
        strategy=strategy,
        proposal=proposal,
        tools=make_tools(state["ctx"]),
    )
    if verdict is None:
        return state

    proposal_out = dict(state.get("proposal", {}))
    # Two-sided strategies express themselves as a list of quotes rather than a
    # single proposal, and decide_action prefers that list. So a verdict has to
    # reach *both* or the review layer silently cannot veto a market maker —
    # which is exactly what happened: the model said "skip quotes, the spread is
    # below costs" and the quotes went out anyway.
    quotes_out = [dict(q) for q in (state.get("quotes") or [])]

    if verdict.action == "hold":
        proposal_out["action"] = "hold"
        proposal_out["qty"] = 0.0
        quotes_out = []
    else:
        proposal_out["action"] = verdict.action
        proposal_out["qty"] = proposal_out.get("qty", 0.0) * verdict.size_multiplier
        for q in quotes_out:
            q["qty"] = float(q.get("qty", 0.0)) * verdict.size_multiplier
        quotes_out = [q for q in quotes_out if q["qty"] > 0]

    return {
        **state,
        "quotes": quotes_out,
        "proposal": proposal_out,
        "thesis": verdict.thesis or state.get("thesis", ""),
        "explanation": verdict.explanation or state.get("explanation", ""),
        "confidence": verdict.confidence,
        "used_llm": True,
        "model": model_name,
        "decided_by": "llm_review",
        "note": verdict.note or state.get("note", ""),
    }


def decide_action(state: AgentState) -> AgentState:
    """Turn the proposal into tool calls.

    This is the only node that records intent. Keeping order placement in one
    place means there is exactly one answer to "why did this agent trade", which
    matters a great deal when debugging a strategy that did something strange.
    """
    ctx = state["ctx"]
    symbol = state.get("symbol", "")

    for order_id in state.get("cancel_ids", []) or []:
        ctx.record({"type": "cancel_order", "order_id": order_id})  # type: ignore[arg-type]

    quotes = state.get("quotes") or []
    if quotes:
        for q in quotes:
            _record_order(ctx, symbol, q)
        return state

    proposal = state.get("proposal", {})
    action = proposal.get("action", "hold")
    qty = float(proposal.get("qty", 0.0) or 0.0)

    if action in ("buy", "sell") and qty > 0:
        _record_order(ctx, symbol, {**proposal, "side": action, "qty": qty})
    else:
        ctx.record(Hold())

    return state


def _record_order(ctx: BundleContext, default_symbol: str, spec: dict[str, Any]) -> None:
    from ..contract import PlaceOrder

    qty = float(spec.get("qty", 0.0) or 0.0)
    if qty <= 0:
        return
    ctx.record(
        PlaceOrder(
            symbol=spec.get("symbol") or default_symbol,
            side=spec.get("side", "buy"),
            qty=qty,
            order_type=spec.get("order_type", "market"),
            limit_price=spec.get("limit_price"),
        )
    )


def reflect(state: AgentState) -> AgentState:
    """Review the last closed position and write a note about it.

    This is what makes agents visibly adapt over a session rather than behaving
    identically forever: the note goes back into the next decision bundle, so
    the agent reads its own history before deciding.
    """
    ctx = state["ctx"]

    if state.get("note"):
        ctx.record(WriteNote(note=state["note"], tag="llm"))
        return state

    closed = [t for t in state["request"].recent_trades if t.realized_pnl != 0.0]
    if not closed:
        return state

    last = closed[-1]
    signals = state.get("signals", {})
    if last.realized_pnl > 0:
        note = (
            f"{last.symbol}: closed for +{last.realized_pnl:.2f}. "
            f"The thesis held; conditions were {_describe(signals)}."
        )
        tag = "worked"
    else:
        note = (
            f"{last.symbol}: closed for {last.realized_pnl:.2f}. "
            f"The thesis failed with conditions {_describe(signals)} — "
            "be slower to enter on a signal this weak."
        )
        tag = "failed"

    ctx.record(WriteNote(note=note, tag=tag))
    return state


def _describe(signals: dict[str, Any]) -> str:
    parts = [
        f"{k}={v:.4g}"
        for k, v in signals.items()
        if isinstance(v, (int, float))
    ]
    return ", ".join(parts[:4]) or "unrecorded"


def explain(state: AgentState) -> AgentState:
    """Fill in anything the strategy did not set, so the feed is never blank.

    Written for someone reading the live feed, not for a log. "No actionable
    signal — conditions did not meet this strategy's entry criteria" is accurate
    and tells a visitor nothing; saying what the agent is waiting for does.
    """
    if not state.get("thesis"):
        symbol = state.get("symbol") or "these markets"
        state = {**state, "thesis": f"nothing worth trading in {symbol} right now"}
    if not state.get("explanation"):
        strategy = state["request"].strategy
        waiting = {
            "momentum": "Waiting for a move big enough to be a trend rather than noise.",
            "contrarian": "Waiting for a price stretched far enough from its average to be worth fading.",
            "market_maker": "Waiting for a spread wide enough to be worth quoting into.",
            "event_binary": "Waiting for the odds to look clearly wrong.",
        }.get(strategy, "Waiting for conditions this strategy trades on.")
        state = {**state, "explanation": waiting}
    if not state.get("decided_by"):
        state = {**state, "decided_by": f"{state['request'].strategy}:deterministic"}
    return state
