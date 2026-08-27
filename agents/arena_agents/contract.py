"""Wire types for the agent decision contract.

Mirrors `engine/crates/arena-sim/src/contract.rs`. Both sides are hand-written
and both are validated against `schemas/fixtures/`, which is what keeps them in
step without a code-generation toolchain.

Everything is permissive on input and strict on output. The engine is the only
producer of requests, so being lenient there costs nothing and survives a field
being added on the Rust side before it is added here. Responses are what the
platform acts on, so those are validated properly.
"""

from __future__ import annotations

from typing import Any, Literal

from pydantic import BaseModel, ConfigDict, Field, field_validator

Side = Literal["buy", "sell"]


class _Lenient(BaseModel):
    """Ignore fields we do not know about rather than rejecting the request.

    Also coerces a JSON `null` into the field's default for containers. A
    serializer on the other side of the boundary that emits `null` for an absent
    map is not doing anything unreasonable, and rejecting it turns a cosmetic
    difference into a 422 on every decision the agent is asked to make.
    """

    model_config = ConfigDict(extra="ignore")

    @field_validator("*", mode="before")
    @classmethod
    def _null_becomes_default(cls, v, info):
        if v is not None:
            return v
        field = cls.model_fields.get(info.field_name)
        if field is not None and field.default_factory is not None:
            return field.default_factory()
        return v


class Quote(_Lenient):
    symbol: str
    bid: float = 0.0
    ask: float = 0.0
    last: float = 0.0
    volume: float = 0.0
    spread_frac: float = 0.0

    @property
    def mid(self) -> float:
        if self.bid > 0 and self.ask > 0:
            return (self.bid + self.ask) / 2
        return self.last


class HistoryBar(_Lenient):
    ts: int
    open: float
    high: float
    low: float
    close: float
    volume: float = 0.0


class BookSide(_Lenient):
    price: float
    qty: float


class BookView(_Lenient):
    symbol: str
    bids: list[BookSide] = Field(default_factory=list)
    asks: list[BookSide] = Field(default_factory=list)


class Technicals(_Lenient):
    last: float = 0.0
    sma_fast: float | None = None
    sma_slow: float | None = None
    ema_fast: float | None = None
    ema_slow: float | None = None
    rsi: float | None = None
    atr: float | None = None
    zscore: float | None = None
    realized_vol: float | None = None
    momentum: float | None = None
    bollinger_upper: float | None = None
    bollinger_lower: float | None = None
    trend_strength: float | None = None


class PositionView(_Lenient):
    symbol: str
    qty: float = 0.0
    avg_price: float = 0.0
    mark: float = 0.0
    unrealized_pnl: float = 0.0
    realized_pnl: float = 0.0
    notional: float = 0.0


class PortfolioView(_Lenient):
    cash: float = 0.0
    equity: float = 0.0
    starting_cash: float = 0.0
    realized_pnl: float = 0.0
    unrealized_pnl: float = 0.0
    gross_exposure: float = 0.0
    net_exposure: float = 0.0
    fees_paid: float = 0.0
    positions: list[PositionView] = Field(default_factory=list)


class TradeView(_Lenient):
    ts: int = 0
    symbol: str = ""
    side: str = ""
    qty: float = 0.0
    price: float = 0.0
    fee: float = 0.0
    realized_pnl: float = 0.0
    vs_agent: bool = False


class OpenOrderView(_Lenient):
    order_id: int
    symbol: str
    side: str
    qty: float = 0.0
    remaining: float = 0.0
    price: float = 0.0
    ts: int = 0


class RiskLimitsView(_Lenient):
    max_position_notional: float = 0.0
    max_gross_exposure: float = 0.0
    max_order_notional: float = 0.0
    max_orders_per_tick: int = 0
    max_drawdown_frac: float = 0.0
    price_collar_frac: float = 0.0
    allow_short: bool = True
    allowed_symbols: list[str] = Field(default_factory=list)


class InstrumentView(_Lenient):
    symbol: str
    class_: str = Field(default="crypto", alias="class")
    settlement: str = "continuous"
    tick_size: float = 0.01
    lot_size: float = 0.0
    venue: str = ""
    is_open: bool = True
    # Per-instrument, and not the same as the agent's own allow_short limit:
    # a Kalshi YES contract cannot be shorted at all, however permissive the
    # agent's limits are.
    shortable: bool = True
    event_title: str | None = None
    expiry: int | None = None

    model_config = ConfigDict(extra="ignore", populate_by_name=True)


class PublicTradeView(_Lenient):
    ts: int = 0
    agent_name: str = ""
    symbol: str = ""
    side: str = ""
    qty: float = 0.0
    price: float = 0.0


class LeaderboardEntry(_Lenient):
    agent_name: str = ""
    equity: float = 0.0
    return_frac: float = 0.0
    sharpe: float = 0.0
    max_drawdown: float = 0.0
    num_trades: int = 0


class StrategyNote(_Lenient):
    ts: int = 0
    note: str = ""
    tag: str = ""


class ScreenRow(_Lenient):
    """One symbol's summary, for choosing what to look at.

    Every symbol in the universe gets one of these every decision. Deep history
    is reserved for what the agent holds, so this is how it sees everything else
    — and the only reason choosing from hundreds of names fits in a decision.
    """

    symbol: str
    last: float = 0.0
    is_open: bool = True
    ret_1: float | None = None
    ret_5: float | None = None
    ret_20: float | None = None
    ret_60: float | None = None
    realized_vol: float | None = None
    rsi: float | None = None
    atr: float | None = None
    range_pos: float | None = None
    volume_ratio: float | None = None
    corr_to_universe: float | None = None


class DecisionRequest(_Lenient):
    session_id: str = ""
    agent_id: int = 0
    agent_name: str = ""
    strategy: str = "momentum"
    mode: Literal["backtest", "live"] = "backtest"
    ts: int = 0
    tick: int = 0
    instruments: list[InstrumentView] = Field(default_factory=list)
    quotes: list[Quote] = Field(default_factory=list)
    # Serialized from Rust as a list of (symbol, value) pairs rather than a map,
    # because serde_json does not guarantee map key ordering and the frontend
    # charts want a stable order.
    history: list[tuple[str, list[HistoryBar]]] = Field(default_factory=list)
    technicals: list[tuple[str, Technicals]] = Field(default_factory=list)
    screen: list[ScreenRow] = Field(default_factory=list)
    books: list[BookView] = Field(default_factory=list)
    portfolio: PortfolioView = Field(default_factory=PortfolioView)
    open_orders: list[OpenOrderView] = Field(default_factory=list)
    recent_trades: list[TradeView] = Field(default_factory=list)
    risk_limits: RiskLimitsView = Field(default_factory=RiskLimitsView)
    public_trades: list[PublicTradeView] = Field(default_factory=list)
    leaderboard: list[LeaderboardEntry] = Field(default_factory=list)
    strategy_notes: list[StrategyNote] = Field(default_factory=list)
    allow_llm: bool = False
    config: dict[str, Any] = Field(default_factory=dict)


# --- actions ---------------------------------------------------------------


class PlaceOrder(BaseModel):
    type: Literal["place_order"] = "place_order"
    symbol: str
    side: Side
    qty: float
    order_type: Literal["market", "limit"] = "market"
    limit_price: float | None = None
    tif: str | None = None


class CancelOrder(BaseModel):
    type: Literal["cancel_order"] = "cancel_order"
    order_id: int


class Hold(BaseModel):
    type: Literal["hold"] = "hold"


class WriteNote(BaseModel):
    type: Literal["write_note"] = "write_note"
    note: str
    tag: str = ""


Action = PlaceOrder | CancelOrder | Hold | WriteNote


class Reasoning(BaseModel):
    thesis: str = ""
    explanation: str = ""
    confidence: float = 0.0
    signals: dict[str, Any] = Field(default_factory=dict)
    decided_by: str = ""
    used_llm: bool = False
    model: str | None = None


class DecisionResponse(BaseModel):
    actions: list[Action] = Field(default_factory=list)
    reasoning: Reasoning = Field(default_factory=Reasoning)
    latency_ms: float = 0.0
    error: str | None = None

    @classmethod
    def hold(cls, reason: str, decided_by: str = "agent") -> "DecisionResponse":
        return cls(
            actions=[Hold()],
            reasoning=Reasoning(
                thesis="no action", explanation=reason, decided_by=decided_by
            ),
        )
