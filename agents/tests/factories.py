"""Builders for decision requests, so tests state only what they care about."""

from __future__ import annotations

from typing import Any

from arena_agents.contract import DecisionRequest

BASE_LIMITS = {
    "max_position_notional": 50_000.0,
    "max_gross_exposure": 100_000.0,
    "max_order_notional": 25_000.0,
    "max_orders_per_tick": 5,
    "max_drawdown_frac": 0.30,
    "price_collar_frac": 0.10,
    "allow_short": True,
    "allowed_symbols": ["BTC-USD"],
}


def bars(n: int = 30, start: float = 100.0, step: float = 0.0) -> list[dict[str, Any]]:
    out = []
    for i in range(n):
        c = start + step * i
        out.append(
            {
                "ts": 1_700_000_000_000_000_000 + i * 86_400_000_000_000,
                "open": c,
                "high": c * 1.005,
                "low": c * 0.995,
                "close": c,
                "volume": 1000.0,
            }
        )
    return out


def request(
    strategy: str = "momentum",
    *,
    symbol: str = "BTC-USD",
    last: float = 100.0,
    spread_frac: float = 0.002,
    technicals: dict[str, Any] | None = None,
    position_qty: float = 0.0,
    cash: float = 100_000.0,
    equity: float = 100_000.0,
    is_open: bool = True,
    asset_class: str = "crypto",
    settlement: str = "continuous",
    allow_short: bool = True,
    limits: dict[str, Any] | None = None,
    open_orders: list[dict[str, Any]] | None = None,
    book: dict[str, Any] | None = None,
    notes: list[dict[str, Any]] | None = None,
    history: list[dict[str, Any]] | None = None,
    recent_trades: list[dict[str, Any]] | None = None,
    allow_llm: bool = False,
    expiry: int | None = None,
    shortable: bool | None = None,
) -> DecisionRequest:
    risk = {**BASE_LIMITS, "allow_short": allow_short, "allowed_symbols": [symbol]}
    if limits:
        risk.update(limits)

    positions = []
    if position_qty != 0.0:
        positions.append(
            {
                "symbol": symbol,
                "qty": position_qty,
                "avg_price": last,
                "mark": last,
                "unrealized_pnl": 0.0,
                "realized_pnl": 0.0,
                "notional": position_qty * last,
            }
        )

    half = last * spread_frac / 2
    return DecisionRequest.model_validate(
        {
            "session_id": "test",
            "agent_id": 1,
            "agent_name": f"test-{strategy}",
            "strategy": strategy,
            "mode": "backtest",
            "allow_llm": allow_llm,
            "instruments": [
                {
                    "symbol": symbol,
                    "class": asset_class,
                    "settlement": settlement,
                    "tick_size": 0.01,
                    "lot_size": 0.00000001,
                    "venue": "TEST",
                    "is_open": is_open,
                    # Event contracts cannot be shorted; everything else can.
                    "shortable": shortable if shortable is not None else settlement != "binary",
                    "expiry": expiry,
                }
            ],
            "quotes": [
                {
                    "symbol": symbol,
                    "bid": last - half,
                    "ask": last + half,
                    "last": last,
                    "volume": 100_000.0,
                    "spread_frac": spread_frac,
                }
            ],
            "history": [(symbol, history if history is not None else bars())],
            "technicals": [(symbol, {"last": last, **(technicals or {})})],
            "books": [
                book
                or {
                    "symbol": symbol,
                    "bids": [{"price": last - half, "qty": 50.0}],
                    "asks": [{"price": last + half, "qty": 50.0}],
                }
            ],
            "portfolio": {
                "cash": cash,
                "equity": equity,
                "starting_cash": 100_000.0,
                "positions": positions,
                "gross_exposure": abs(position_qty) * last,
                "net_exposure": position_qty * last,
            },
            "open_orders": open_orders or [],
            "recent_trades": recent_trades or [],
            "risk_limits": risk,
            "strategy_notes": notes or [],
        }
    )


def orders(response) -> list:
    return [a for a in response.actions if a.type == "place_order"]


def cancels(response) -> list:
    return [a for a in response.actions if a.type == "cancel_order"]


def notes_written(response) -> list:
    return [a for a in response.actions if a.type == "write_note"]
