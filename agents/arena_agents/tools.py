"""The tools an agent can call.

Fifteen of them, and they are real LangChain tools bound to the model, not a
prompt that describes an API. That matters for behaviour as well as honesty: an
LLM that has to *ask* for the order book before quoting behaves differently from
one handed a wall of JSON it did not request.

Tools read through a `ToolContext`. In a backtest the context is backed by the
decision bundle the engine already sent, which makes tool calls free and the
whole run reproducible. In the live arena it is backed by HTTP calls to the Go
platform. The tool signatures — and therefore the agent graphs — are identical
either way, which is the point: an agent cannot behave differently in a backtest
because it noticed it was in one.

`place_order` and `cancel_order` do not execute anything. They record intent,
which the platform then validates against server-side risk limits before any of
it reaches the engine. An agent's tool call is a request, never an instruction.
"""

from __future__ import annotations

import json
from typing import Any, Protocol

from langchain_core.tools import BaseTool, StructuredTool

from .contract import (
    Action,
    BookView,
    CancelOrder,
    DecisionRequest,
    HistoryBar,
    LeaderboardEntry,
    PlaceOrder,
    PositionView,
    PublicTradeView,
    Quote,
    RiskLimitsView,
    StrategyNote,
    Technicals,
    TradeView,
    WriteNote,
)


class ToolContext(Protocol):
    """What the tools need, however it is sourced."""

    def quote(self, symbol: str) -> Quote | None: ...
    def price_history(self, symbol: str, window: int) -> list[HistoryBar]: ...
    def technicals(self, symbol: str) -> Technicals | None: ...
    def book(self, symbol: str, depth: int) -> BookView | None: ...
    def positions(self) -> list[PositionView]: ...
    def trade_history(self, limit: int) -> list[TradeView]: ...
    def portfolio_summary(self) -> dict[str, Any]: ...
    def risk_limits(self) -> RiskLimitsView: ...
    def open_orders(self) -> list[dict[str, Any]]: ...
    def market_calendar(self, symbol: str) -> dict[str, Any]: ...
    def other_agents_trades(self, limit: int) -> list[PublicTradeView]: ...
    def leaderboard(self) -> list[LeaderboardEntry]: ...
    def event_market(self, symbol: str) -> dict[str, Any] | None: ...
    def notes(self) -> list[StrategyNote]: ...
    def record(self, action: Action) -> None: ...
    def tradable_symbols(self) -> list[str]: ...


class BundleContext:
    """A context backed by the decision bundle the engine already sent.

    Every tool call is a dictionary lookup. In a 17,000-bar backtest that is the
    difference between a run that finishes in seconds and one that spends its
    life in HTTP round trips.
    """

    def __init__(self, request: DecisionRequest) -> None:
        self.request = request
        self.pending: list[Action] = []
        self._quotes = {q.symbol: q for q in request.quotes}
        self._history = dict(request.history)
        self._technicals = dict(request.technicals)
        self._books = {b.symbol: b for b in request.books}
        self._instruments = {i.symbol: i for i in request.instruments}

    # --- reads -------------------------------------------------------------

    def quote(self, symbol: str) -> Quote | None:
        return self._quotes.get(symbol)

    def price_history(self, symbol: str, window: int) -> list[HistoryBar]:
        bars = self._history.get(symbol, [])
        return bars[-window:] if window > 0 else bars

    def technicals(self, symbol: str) -> Technicals | None:
        return self._technicals.get(symbol)

    def book(self, symbol: str, depth: int) -> BookView | None:
        b = self._books.get(symbol)
        if b is None:
            return None
        return BookView(symbol=b.symbol, bids=b.bids[:depth], asks=b.asks[:depth])

    def positions(self) -> list[PositionView]:
        return list(self.request.portfolio.positions)

    def trade_history(self, limit: int) -> list[TradeView]:
        return list(self.request.recent_trades)[-limit:]

    def portfolio_summary(self) -> dict[str, Any]:
        p = self.request.portfolio
        return {
            "cash": p.cash,
            "equity": p.equity,
            "starting_cash": p.starting_cash,
            "realized_pnl": p.realized_pnl,
            "unrealized_pnl": p.unrealized_pnl,
            "gross_exposure": p.gross_exposure,
            "net_exposure": p.net_exposure,
            "fees_paid": p.fees_paid,
            "return_frac": (p.equity / p.starting_cash - 1.0) if p.starting_cash else 0.0,
        }

    def risk_limits(self) -> RiskLimitsView:
        return self.request.risk_limits

    def open_orders(self) -> list[dict[str, Any]]:
        return [o.model_dump() for o in self.request.open_orders]

    def market_calendar(self, symbol: str) -> dict[str, Any]:
        inst = self._instruments.get(symbol)
        if inst is None:
            return {"symbol": symbol, "known": False}
        return {
            "symbol": symbol,
            "known": True,
            "is_open": inst.is_open,
            "venue": inst.venue,
            "asset_class": inst.class_,
            # Crypto has no calendar; everything else does.
            "trades_continuously": inst.class_ == "crypto",
            "expiry": inst.expiry,
        }

    def other_agents_trades(self, limit: int) -> list[PublicTradeView]:
        return list(self.request.public_trades)[-limit:]

    def leaderboard(self) -> list[LeaderboardEntry]:
        return list(self.request.leaderboard)

    def event_market(self, symbol: str) -> dict[str, Any] | None:
        inst = self._instruments.get(symbol)
        if inst is None or inst.settlement != "binary":
            return None
        q = self._quotes.get(symbol)
        return {
            "symbol": symbol,
            "title": inst.event_title or symbol,
            "yes_price": q.last if q else 0.0,
            "yes_bid": q.bid if q else 0.0,
            "yes_ask": q.ask if q else 0.0,
            # A binary contract's price *is* the market's probability estimate.
            "implied_probability": q.mid if q else 0.0,
            "expiry": inst.expiry,
            "is_open": inst.is_open,
        }

    def notes(self) -> list[StrategyNote]:
        return list(self.request.strategy_notes)

    def tradable_symbols(self) -> list[str]:
        allowed = set(self.request.risk_limits.allowed_symbols)
        return [
            i.symbol
            for i in self.request.instruments
            if i.is_open and (not allowed or i.symbol in allowed)
        ]

    # --- writes ------------------------------------------------------------

    def record(self, action: Action) -> None:
        self.pending.append(action)


def _fmt(value: Any) -> str:
    """Tool results go into the model's context, so keep them compact."""
    return json.dumps(value, default=str, separators=(",", ":"))


def make_tools(ctx: ToolContext) -> list[BaseTool]:
    """Build the tool set bound to one decision's context."""

    def get_quote(symbol: str) -> str:
        """Current bid, ask, last price, volume and spread for one instrument."""
        q = ctx.quote(symbol)
        if q is None:
            return _fmt({"error": f"no quote for {symbol}"})
        return _fmt(
            {
                "symbol": q.symbol,
                "bid": q.bid,
                "ask": q.ask,
                "mid": q.mid,
                "last": q.last,
                "volume": q.volume,
                "spread_frac": q.spread_frac,
            }
        )

    def get_price_history(symbol: str, window: int = 50) -> str:
        """Recent OHLCV bars for an instrument, oldest first."""
        bars = ctx.price_history(symbol, window)
        if not bars:
            return _fmt({"error": f"no history for {symbol}"})
        return _fmt(
            {
                "symbol": symbol,
                "bars": [
                    {"t": b.ts, "o": b.open, "h": b.high, "l": b.low, "c": b.close, "v": b.volume}
                    for b in bars
                ],
            }
        )

    def get_technicals(symbol: str) -> str:
        """Moving averages, RSI, ATR, z-score, realised volatility and momentum."""
        t = ctx.technicals(symbol)
        if t is None:
            return _fmt({"error": f"no technicals for {symbol}"})
        return _fmt(t.model_dump(exclude_none=True))

    def get_order_book(symbol: str, depth: int = 5) -> str:
        """Aggregated bid and ask depth for an instrument."""
        b = ctx.book(symbol, depth)
        if b is None:
            return _fmt({"error": f"no book for {symbol}"})
        return _fmt(
            {
                "symbol": b.symbol,
                "bids": [[s.price, s.qty] for s in b.bids],
                "asks": [[s.price, s.qty] for s in b.asks],
            }
        )

    def get_own_positions() -> str:
        """Your currently open positions with mark-to-market P&L."""
        return _fmt([p.model_dump() for p in ctx.positions()])

    def get_own_trade_history(limit: int = 20) -> str:
        """Your most recent fills, including fees and realised P&L."""
        return _fmt([t.model_dump() for t in ctx.trade_history(limit)])

    def get_portfolio() -> str:
        """Your cash, equity, exposure and total return."""
        return _fmt(ctx.portfolio_summary())

    def get_risk_limits() -> str:
        """The limits the platform enforces on you. Orders beyond these are refused."""
        return _fmt(ctx.risk_limits().model_dump())

    def get_open_orders() -> str:
        """Your resting orders that have not filled or been cancelled."""
        return _fmt(ctx.open_orders())

    def get_market_calendar(symbol: str) -> str:
        """Whether a market is open, and whether it trades continuously."""
        return _fmt(ctx.market_calendar(symbol))

    def get_other_agents_public_trades(limit: int = 20) -> str:
        """Recent trades by other agents in this arena."""
        return _fmt([t.model_dump() for t in ctx.other_agents_trades(limit)])

    def get_leaderboard() -> str:
        """Every agent's standing: equity, return, Sharpe and drawdown."""
        return _fmt([e.model_dump() for e in ctx.leaderboard()])

    def get_event_market(symbol: str) -> str:
        """For a binary event contract: the question, its price and implied probability."""
        m = ctx.event_market(symbol)
        if m is None:
            return _fmt({"error": f"{symbol} is not a binary event market"})
        return _fmt(m)

    def read_strategy_notes() -> str:
        """Notes you wrote to yourself after earlier trades."""
        return _fmt([n.model_dump() for n in ctx.notes()])

    def place_order(
        symbol: str,
        side: str,
        qty: float,
        order_type: str = "market",
        limit_price: float | None = None,
    ) -> str:
        """Request an order. The platform validates it against your risk limits
        before it reaches the market, and may refuse it."""
        side = side.lower().strip()
        if side not in ("buy", "sell"):
            return _fmt({"error": f"side must be buy or sell, got {side!r}"})
        order_type = order_type.lower().strip()
        if order_type not in ("market", "limit"):
            order_type = "market"
        if order_type == "limit" and limit_price is None:
            return _fmt({"error": "a limit order needs a limit_price"})
        try:
            qty = float(qty)
        except (TypeError, ValueError):
            return _fmt({"error": f"qty {qty!r} is not a number"})
        if not qty > 0:
            return _fmt({"error": "qty must be positive; use the other side to reduce"})

        ctx.record(
            PlaceOrder(
                symbol=symbol,
                side=side,  # type: ignore[arg-type]
                qty=qty,
                order_type=order_type,  # type: ignore[arg-type]
                limit_price=limit_price,
            )
        )
        return _fmt({"submitted": {"symbol": symbol, "side": side, "qty": qty, "type": order_type}})

    def cancel_order(order_id: int) -> str:
        """Cancel one of your resting orders."""
        ctx.record(CancelOrder(order_id=int(order_id)))
        return _fmt({"cancelling": order_id})

    def write_strategy_note(note: str, tag: str = "") -> str:
        """Record a lesson for your future self. You will see it on later ticks."""
        ctx.record(WriteNote(note=note, tag=tag))
        return _fmt({"noted": note})

    functions = [
        get_quote,
        get_price_history,
        get_technicals,
        get_order_book,
        get_own_positions,
        get_own_trade_history,
        get_portfolio,
        get_risk_limits,
        get_open_orders,
        get_market_calendar,
        get_other_agents_public_trades,
        get_leaderboard,
        get_event_market,
        read_strategy_notes,
        place_order,
        cancel_order,
        write_strategy_note,
    ]
    return [StructuredTool.from_function(f) for f in functions]


TOOL_NAMES = [
    "get_quote",
    "get_price_history",
    "get_technicals",
    "get_order_book",
    "get_own_positions",
    "get_own_trade_history",
    "get_portfolio",
    "get_risk_limits",
    "get_open_orders",
    "get_market_calendar",
    "get_other_agents_public_trades",
    "get_leaderboard",
    "get_event_market",
    "read_strategy_notes",
    "place_order",
    "cancel_order",
    "write_strategy_note",
]
