//! The discrete-event simulator.
//!
//! This is the piece that makes "backtest through to live paper trading" a true
//! statement rather than a marketing one. There is exactly one implementation of
//! the book, the fills, and the accounting. A backtest advances the clock by
//! replaying historical bars; the live arena advances it with wall-clock market
//! ticks. Neither the book nor the fill kernel can tell which is happening.
//!
//! Liquidity is modelled the same way in both: each interval the book is seeded
//! with a synthetic ladder derived from the real quote, agent orders match into
//! that same book, and agents can therefore cross *each other* before ever
//! touching the synthetic depth. Fills against synthetic liquidity additionally
//! pay the impact and latency terms from the C++ kernel, because the invisible
//! half of market impact — liquidity stepping away as you trade — is not in any
//! historical ladder. Fills between two agents do not pay it: both sides are
//! real resting orders at an agreed price.

use crate::contract::{Action, Mode};
use arena_core::{
    AgentId, BookSnapshot, Instrument, InstrumentId, Notional, Order, OrderBook, OrderId,
    OrderKind, Portfolio, Price, Qty, Side, TimeInForce, Trade, Ts, LIQUIDITY_AGENT,
};
use crate::fillmodel::FillModel;
use arena_kernels::Kernels;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;

/// A fill from one agent's point of view.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FillRecord {
    pub ts: Ts,
    pub instrument: InstrumentId,
    pub symbol: String,
    pub side: Side,
    pub qty: Qty,
    pub price: Price,
    pub fee: Notional,
    /// P&L realised by this fill; non-zero only when it reduced a position.
    pub realized_pnl: Notional,
    /// True when the counterparty was another agent rather than seeded liquidity.
    pub vs_agent: bool,
    pub order_id: OrderId,
}

/// A completed open-to-flat cycle in one instrument. Win rate and profit factor
/// are computed over these, not over individual fills — scaling out of a winner
/// in three clips is one good trade, not three.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RoundTrip {
    pub instrument: InstrumentId,
    pub symbol: String,
    pub opened_ts: Ts,
    pub closed_ts: Ts,
    pub pnl: Notional,
    pub fees: Notional,
    /// True if the cycle was still open when the session ended and was closed
    /// at the final mark.
    pub forced_close: bool,
}

/// Why an order was not accepted. The engine rejects only for mechanical
/// reasons; policy rejections (risk limits) happen a layer up, in Go.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case", tag = "reason")]
pub enum RejectReason {
    UnknownSymbol { symbol: String },
    MarketClosed { symbol: String },
    ZeroQuantityAfterRounding,
    NoLiquidity,
    ShortNotPermitted { symbol: String },
    InsufficientCash { required: f64, available: f64 },
}

#[derive(Debug, Clone, Default)]
pub struct SubmitOutcome {
    pub order_id: OrderId,
    pub fills: Vec<FillRecord>,
    pub resting: Qty,
    pub rejected: Option<RejectReason>,
}

impl SubmitOutcome {
    pub fn filled_qty(&self) -> Qty {
        self.fills.iter().fold(Qty::ZERO, |a, f| a + f.qty)
    }
    pub fn is_rejected(&self) -> bool {
        self.rejected.is_some()
    }
}

/// How much synthetic depth to place around the quote each interval.
#[derive(Debug, Clone, Copy, Serialize, Deserialize)]
pub struct LiquidityProfile {
    /// Number of price levels seeded on each side.
    pub levels: usize,
    /// Spacing between levels as a fraction of price.
    pub level_spacing_frac: f64,
    /// Quantity at the touch, as a fraction of the interval's volume.
    pub touch_frac_of_volume: f64,
    /// Multiplier applied to each successive level's size — real books get
    /// deeper away from the touch.
    pub depth_growth: f64,
    /// Fallback quantity when no volume figure is available.
    pub fallback_qty: f64,
}

impl Default for LiquidityProfile {
    fn default() -> Self {
        Self {
            levels: 8,
            level_spacing_frac: 0.0005,
            touch_frac_of_volume: 0.02,
            depth_growth: 1.6,
            fallback_qty: 10.0,
        }
    }
}

#[derive(Debug, Clone, Copy, Serialize, Deserialize)]
pub struct EngineConfig {
    pub mode: Mode,
    pub fill_params: FillModel,
    pub liquidity: LiquidityProfile,
    /// Reject a buy that would take cash below zero. Off by default for the
    /// live arena, where the Go risk layer owns this policy and can express it
    /// more precisely (margin, per-instrument caps) than the engine can.
    pub enforce_cash: bool,
}

impl Default for EngineConfig {
    fn default() -> Self {
        Self {
            mode: Mode::Backtest,
            fill_params: FillModel::default(),
            liquidity: LiquidityProfile::default(),
            enforce_cash: true,
        }
    }
}

/// Per-instrument market state, updated each interval.
#[derive(Debug, Clone, Copy, Default)]
pub struct MarketState {
    pub bid: Price,
    pub ask: Price,
    pub last: Price,
    pub volume: Qty,
    pub is_open: bool,
}

impl MarketState {
    pub fn mid(&self) -> Price {
        if self.bid.is_zero() || self.ask.is_zero() {
            self.last
        } else {
            Price((self.bid.raw() + self.ask.raw()) / 2)
        }
    }
}

pub struct SimEngine {
    pub config: EngineConfig,
    kernels: Kernels,
    instruments: Vec<Instrument>,
    by_symbol: HashMap<String, InstrumentId>,
    books: HashMap<InstrumentId, OrderBook>,
    market: HashMap<InstrumentId, MarketState>,
    portfolios: HashMap<AgentId, Portfolio>,
    fills: HashMap<AgentId, Vec<FillRecord>>,
    round_trips: HashMap<AgentId, Vec<RoundTrip>>,
    /// Open cycle per (agent, instrument): when it started and its running P&L.
    open_cycle: HashMap<(AgentId, InstrumentId), (Ts, Notional, Notional)>,
    /// Every trade in the session, for the public tape.
    pub tape: Vec<Trade>,
    next_order_id: OrderId,
    ts: Ts,
}

impl SimEngine {
    pub fn new(instruments: Vec<Instrument>, config: EngineConfig) -> Self {
        let by_symbol = instruments
            .iter()
            .map(|i| (i.symbol.clone(), i.id))
            .collect();
        let books = instruments
            .iter()
            .map(|i| (i.id, OrderBook::new(i.id)))
            .collect();
        Self {
            config,
            kernels: Kernels::cpp(),
            instruments,
            by_symbol,
            books,
            market: HashMap::new(),
            portfolios: HashMap::new(),
            fills: HashMap::new(),
            round_trips: HashMap::new(),
            open_cycle: HashMap::new(),
            tape: Vec::new(),
            next_order_id: 1,
            ts: 0,
        }
    }

    pub fn ts(&self) -> Ts {
        self.ts
    }

    pub fn set_ts(&mut self, ts: Ts) {
        self.ts = ts;
    }

    pub fn instruments(&self) -> &[Instrument] {
        &self.instruments
    }

    pub fn instrument(&self, id: InstrumentId) -> Option<&Instrument> {
        self.instruments.iter().find(|i| i.id == id)
    }

    pub fn lookup(&self, symbol: &str) -> Option<InstrumentId> {
        self.by_symbol.get(symbol).copied()
    }

    pub fn symbol_of(&self, id: InstrumentId) -> String {
        self.instrument(id)
            .map(|i| i.symbol.clone())
            .unwrap_or_default()
    }

    pub fn register_agent(&mut self, agent: AgentId, starting_cash: Notional) {
        self.portfolios
            .insert(agent, Portfolio::new(agent, starting_cash));
        self.fills.entry(agent).or_default();
        self.round_trips.entry(agent).or_default();
    }

    pub fn portfolio(&self, agent: AgentId) -> Option<&Portfolio> {
        self.portfolios.get(&agent)
    }

    pub fn agents(&self) -> Vec<AgentId> {
        let mut v: Vec<AgentId> = self.portfolios.keys().copied().collect();
        v.sort_unstable();
        v
    }

    pub fn fills_for(&self, agent: AgentId) -> &[FillRecord] {
        self.fills.get(&agent).map(|v| v.as_slice()).unwrap_or(&[])
    }

    pub fn round_trips_for(&self, agent: AgentId) -> &[RoundTrip] {
        self.round_trips
            .get(&agent)
            .map(|v| v.as_slice())
            .unwrap_or(&[])
    }

    pub fn market_state(&self, id: InstrumentId) -> MarketState {
        self.market.get(&id).copied().unwrap_or_default()
    }

    pub fn book_snapshot(&self, id: InstrumentId, depth: usize) -> Option<BookSnapshot> {
        self.books.get(&id).map(|b| b.snapshot(depth, self.ts))
    }

    /// Current marks for every instrument, used to value portfolios.
    pub fn marks(&self) -> HashMap<InstrumentId, Price> {
        self.market
            .iter()
            .map(|(id, m)| (*id, if m.last.is_zero() { m.mid() } else { m.last }))
            .collect()
    }

    pub fn equity(&self, agent: AgentId) -> Notional {
        let marks = self.marks();
        self.portfolios
            .get(&agent)
            .map(|p| p.equity(&marks))
            .unwrap_or(Notional::ZERO)
    }

    /// Publish a new quote and reseed synthetic liquidity around it.
    ///
    /// Reseeding rather than accumulating matters: stale synthetic depth from a
    /// previous interval would let an agent buy at yesterday's price, which is
    /// the single easiest way to build a backtest that prints free money.
    pub fn update_market(
        &mut self,
        id: InstrumentId,
        ts: Ts,
        bid: Price,
        ask: Price,
        last: Price,
        volume: Qty,
        is_open: bool,
    ) {
        self.ts = ts.max(self.ts);
        self.market.insert(
            id,
            MarketState {
                bid,
                ask,
                last,
                volume,
                is_open,
            },
        );

        let Some(book) = self.books.get_mut(&id) else {
            return;
        };
        book.clear_agent_levels(LIQUIDITY_AGENT);
        if !is_open || bid.is_zero() || ask.is_zero() {
            // A closed market has no liquidity. Agent orders may still rest,
            // and will be matched when the session reopens.
            return;
        }

        let profile = self.config.liquidity;
        let base_qty = if volume.is_positive() {
            volume.scale_f64(profile.touch_frac_of_volume)
        } else {
            Qty::from_f64(profile.fallback_qty)
        };
        if !base_qty.is_positive() {
            return;
        }

        let inst = self.instruments.iter().find(|i| i.id == id).cloned();
        let mut orders = Vec::with_capacity(profile.levels * 2);
        let mut qty = base_qty;
        for level in 0..profile.levels {
            let offset = 1.0 + profile.level_spacing_frac * level as f64;
            let bid_px = Price::from_f64(bid.to_f64() / offset);
            let ask_px = Price::from_f64(ask.to_f64() * offset);
            let (bid_px, ask_px) = match &inst {
                Some(i) => (i.normalize_price(bid_px), i.normalize_price(ask_px)),
                None => (bid_px, ask_px),
            };
            if bid_px.is_positive() {
                orders.push((Side::Buy, bid_px, qty));
            }
            if ask_px.is_positive() {
                orders.push((Side::Sell, ask_px, qty));
            }
            qty = qty.scale_f64(profile.depth_growth);
        }

        for (side, price, qty) in orders {
            let oid = self.next_order_id;
            self.next_order_id += 1;
            let order = Order {
                id: oid,
                agent_id: LIQUIDITY_AGENT,
                instrument: id,
                side,
                kind: OrderKind::Limit { price },
                qty,
                ts,
                tif: TimeInForce::Gtc,
            };
            // Seeded liquidity is passive by construction (it is placed at or
            // outside the quote), so any trades it produces would be against a
            // resting agent order — which is a real fill and must be booked.
            let result = self.books.get_mut(&id).expect("book exists").submit(&order);
            for trade in &result.trades {
                self.book_trade(trade.clone(), true);
            }
        }
    }

    /// Translate an agent action into an order and submit it.
    pub fn apply_action(&mut self, agent: AgentId, action: &Action) -> Option<SubmitOutcome> {
        match action {
            Action::PlaceOrder {
                symbol,
                side,
                qty,
                order_type,
                limit_price,
                tif,
            } => {
                let Some(id) = self.lookup(symbol) else {
                    return Some(SubmitOutcome {
                        rejected: Some(RejectReason::UnknownSymbol {
                            symbol: symbol.clone(),
                        }),
                        ..Default::default()
                    });
                };
                let side = if side.eq_ignore_ascii_case("sell") {
                    Side::Sell
                } else {
                    Side::Buy
                };
                let kind = if order_type.eq_ignore_ascii_case("limit") {
                    match limit_price {
                        Some(p) => OrderKind::Limit {
                            price: Price::from_f64(*p),
                        },
                        // A limit order with no price is a malformed request;
                        // treating it as a market order would be a silent and
                        // potentially expensive reinterpretation.
                        None => {
                            return Some(SubmitOutcome {
                                rejected: Some(RejectReason::ZeroQuantityAfterRounding),
                                ..Default::default()
                            })
                        }
                    }
                } else {
                    OrderKind::Market
                };
                let tif = match tif.as_deref() {
                    Some("ioc") => TimeInForce::Ioc,
                    Some("fok") => TimeInForce::Fok,
                    _ if matches!(kind, OrderKind::Market) => TimeInForce::Ioc,
                    _ => TimeInForce::Gtc,
                };
                Some(self.submit(agent, id, side, kind, Qty::from_f64(*qty), tif))
            }
            Action::CancelOrder { order_id } => {
                self.cancel(agent, *order_id);
                None
            }
            Action::Hold | Action::WriteNote { .. } => None,
        }
    }

    /// Submit an order on behalf of an agent.
    pub fn submit(
        &mut self,
        agent: AgentId,
        id: InstrumentId,
        side: Side,
        kind: OrderKind,
        qty: Qty,
        tif: TimeInForce,
    ) -> SubmitOutcome {
        let Some(inst) = self.instrument(id).cloned() else {
            return SubmitOutcome {
                rejected: Some(RejectReason::UnknownSymbol {
                    symbol: id.to_string(),
                }),
                ..Default::default()
            };
        };
        let state = self.market_state(id);
        if !state.is_open {
            return SubmitOutcome {
                rejected: Some(RejectReason::MarketClosed {
                    symbol: inst.symbol.clone(),
                }),
                ..Default::default()
            };
        }

        let qty = inst.normalize_qty(qty.abs());
        if !qty.is_positive() {
            return SubmitOutcome {
                rejected: Some(RejectReason::ZeroQuantityAfterRounding),
                ..Default::default()
            };
        }

        if side == Side::Sell && !inst.shortable {
            let held = self
                .portfolios
                .get(&agent)
                .map(|p| p.position(id).qty)
                .unwrap_or(Qty::ZERO);
            if qty > held {
                return SubmitOutcome {
                    rejected: Some(RejectReason::ShortNotPermitted {
                        symbol: inst.symbol.clone(),
                    }),
                    ..Default::default()
                };
            }
        }

        if self.config.enforce_cash && side == Side::Buy {
            let reference = if state.ask.is_positive() {
                state.ask
            } else {
                state.mid()
            };
            let required = reference.notional(qty);
            let available = self
                .portfolios
                .get(&agent)
                .map(|p| p.cash)
                .unwrap_or(Notional::ZERO);
            if required > available {
                return SubmitOutcome {
                    rejected: Some(RejectReason::InsufficientCash {
                        required: required.to_f64(),
                        available: available.to_f64(),
                    }),
                    ..Default::default()
                };
            }
        }

        let kind = match kind {
            OrderKind::Limit { price } => OrderKind::Limit {
                price: inst.normalize_price(price),
            },
            OrderKind::Market => OrderKind::Market,
        };

        let oid = self.next_order_id;
        self.next_order_id += 1;
        let order = Order {
            id: oid,
            agent_id: agent,
            instrument: id,
            side,
            kind,
            qty,
            ts: self.ts,
            tif,
        };

        let result = self.books.get_mut(&id).expect("book exists").submit(&order);

        let mut outcome = SubmitOutcome {
            order_id: oid,
            resting: result.resting,
            ..Default::default()
        };
        if result.trades.is_empty() && result.resting.is_zero() {
            outcome.rejected = Some(RejectReason::NoLiquidity);
        }
        for trade in &result.trades {
            let recorded = self.book_trade(trade.clone(), false);
            outcome.fills.extend(recorded);
        }
        outcome
    }

    /// Book a trade into both sides' portfolios, applying the impact and
    /// latency adjustment when one side is seeded liquidity.
    ///
    /// Returns the fill records belonging to the taker, which is what the
    /// submitting caller wants back.
    fn book_trade(&mut self, trade: Trade, _seeded: bool) -> Vec<FillRecord> {
        let symbol = self.symbol_of(trade.instrument);
        let vs_agent = trade.is_agent_vs_agent();

        // Impact and latency represent liquidity reacting to your order. That
        // only makes sense against the synthetic book: when two agents cross,
        // both sides are real resting interest at an agreed price.
        let taker_price = if vs_agent {
            trade.price
        } else {
            let state = self.market_state(trade.instrument);
            let params = self.config.fill_params.to_ffi(state.volume.to_f64());
            let adverse = self.kernels.impact_frac(trade.qty.to_f64(), &params)
                + self.kernels.latency_drift_frac(&params);
            let sign = if trade.taker_side == Side::Buy { 1.0 } else { -1.0 };
            Price::from_f64(trade.price.to_f64() * (1.0 + sign * adverse))
        };

        let fee_frac = self.config.fill_params.taker_fee_bps / 10_000.0;
        let maker_fee_frac = self.config.fill_params.maker_fee_bps / 10_000.0;

        let mut out = Vec::new();
        let sides = [
            (trade.taker_agent, trade.taker_side, taker_price, fee_frac, trade.taker_order, true),
            (
                trade.maker_agent,
                trade.taker_side.opposite(),
                trade.price,
                maker_fee_frac,
                trade.maker_order,
                false,
            ),
        ];

        for (agent, side, price, fee_rate, order_id, is_taker) in sides {
            if agent == LIQUIDITY_AGENT {
                continue;
            }
            let fee = Notional::from_f64(price.notional(trade.qty).to_f64().abs() * fee_rate);
            let realized = {
                let Some(pf) = self.portfolios.get_mut(&agent) else {
                    continue;
                };
                let before = pf.position(trade.instrument);
                pf.apply_fill(trade.instrument, side, price, trade.qty, fee);
                let after = pf.position(trade.instrument);
                let realized = after.realized_pnl - before.realized_pnl;

                // Round-trip bookkeeping: a cycle opens when a position leaves
                // flat and closes when it returns to flat.
                let key = (agent, trade.instrument);
                if before.is_flat() && !after.is_flat() {
                    self.open_cycle.insert(key, (trade.ts, Notional::ZERO, Notional::ZERO));
                }
                if let Some(entry) = self.open_cycle.get_mut(&key) {
                    entry.1 += realized;
                    entry.2 += fee;
                }
                if !before.is_flat() && after.is_flat() {
                    if let Some((opened, pnl, fees)) = self.open_cycle.remove(&key) {
                        self.round_trips.entry(agent).or_default().push(RoundTrip {
                            instrument: trade.instrument,
                            symbol: symbol.clone(),
                            opened_ts: opened,
                            closed_ts: trade.ts,
                            pnl,
                            fees,
                            forced_close: false,
                        });
                    }
                }
                realized
            };

            let record = FillRecord {
                ts: trade.ts,
                instrument: trade.instrument,
                symbol: symbol.clone(),
                side,
                qty: trade.qty,
                price,
                fee,
                realized_pnl: realized,
                vs_agent,
                order_id,
            };
            self.fills.entry(agent).or_default().push(record.clone());
            if is_taker {
                out.push(record);
            }
        }

        self.tape.push(trade);
        out
    }

    pub fn cancel(&mut self, agent: AgentId, order_id: OrderId) -> bool {
        // Only the owner may cancel: without this check an agent could cancel a
        // rival's resting quotes, which is not a strategy we intend to allow.
        let owns = self
            .books
            .values()
            .any(|b| b.open_orders_for(agent).iter().any(|o| o.id == order_id));
        if !owns {
            return false;
        }
        self.books
            .values_mut()
            .any(|b| b.cancel(order_id).is_ok())
    }

    pub fn open_orders_for(&self, agent: AgentId) -> Vec<(InstrumentId, arena_core::RestingOrder)> {
        self.books
            .iter()
            .flat_map(|(id, b)| b.open_orders_for(agent).into_iter().map(move |o| (*id, o)))
            .collect()
    }

    /// Cancel every order for an agent across all books. Used when the risk
    /// layer halts it.
    pub fn halt_agent(&mut self, agent: AgentId) -> usize {
        self.books
            .values_mut()
            .map(|b| b.cancel_all_for_agent(agent).len())
            .sum()
    }

    /// Settle a resolved binary market for every agent holding it.
    pub fn settle_binary(&mut self, id: InstrumentId, resolved_yes: bool) {
        let outcome = if resolved_yes { Price::ONE } else { Price::ZERO };
        let symbol = self.symbol_of(id);
        let ts = self.ts;
        let agents: Vec<AgentId> = self.portfolios.keys().copied().collect();
        for agent in agents {
            let held = self
                .portfolios
                .get(&agent)
                .map(|p| p.position(id).qty)
                .unwrap_or(Qty::ZERO);
            if held.is_zero() {
                continue;
            }
            let before = self.portfolios[&agent].position(id).realized_pnl;
            if let Some(pf) = self.portfolios.get_mut(&agent) {
                pf.settle_binary(id, outcome);
            }
            let after = self.portfolios[&agent].position(id).realized_pnl;
            let key = (agent, id);
            let (opened, prior_pnl, fees) = self
                .open_cycle
                .remove(&key)
                .unwrap_or((ts, Notional::ZERO, Notional::ZERO));
            self.round_trips.entry(agent).or_default().push(RoundTrip {
                instrument: id,
                symbol: symbol.clone(),
                opened_ts: opened,
                closed_ts: ts,
                pnl: prior_pnl + (after - before),
                fees,
                forced_close: false,
            });
        }
        self.market.insert(
            id,
            MarketState {
                bid: outcome,
                ask: outcome,
                last: outcome,
                volume: Qty::ZERO,
                is_open: false,
            },
        );
    }

    /// Close every open position at the current mark. Called at the end of a
    /// backtest so an unrealised gain does not masquerade as a completed trade,
    /// and so win rate counts every position the strategy took.
    pub fn force_close_all(&mut self) {
        let marks = self.marks();
        let open: Vec<((AgentId, InstrumentId), (Ts, Notional, Notional))> =
            self.open_cycle.drain().collect();
        for ((agent, id), (opened, pnl, fees)) in open {
            let Some(pf) = self.portfolios.get(&agent) else {
                continue;
            };
            let pos = pf.position(id);
            if pos.is_flat() {
                continue;
            }
            let mark = marks.get(&id).copied().unwrap_or(pos.avg_price);
            let unrealized = pos.unrealized_pnl(mark);
            let symbol = self.symbol_of(id);
            self.round_trips.entry(agent).or_default().push(RoundTrip {
                instrument: id,
                symbol,
                opened_ts: opened,
                closed_ts: self.ts,
                pnl: pnl + unrealized,
                fees,
                forced_close: true,
            });
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn engine() -> SimEngine {
        let instruments = vec![Instrument::crypto(1, "BTC-USD", "COINBASE", 0.01, 0.00000001)];
        // Isolate the book mechanics from the impact model in most tests.
        let cfg = EngineConfig {
            fill_params: crate::fillmodel::FillModel::frictionless(),
            ..Default::default()
        };
        let mut e = SimEngine::new(instruments, cfg);
        e.register_agent(1, Notional::from_f64(100_000.0));
        e.register_agent(2, Notional::from_f64(100_000.0));
        e
    }

    fn quote(e: &mut SimEngine, bid: f64, ask: f64, vol: f64) {
        e.update_market(
            1,
            1_000,
            Price::from_f64(bid),
            Price::from_f64(ask),
            Price::from_f64((bid + ask) / 2.0),
            Qty::from_f64(vol),
            true,
        );
    }

    #[test]
    fn seeded_liquidity_creates_a_two_sided_book() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1000.0);
        let s = e.book_snapshot(1, 20).unwrap();
        assert!(!s.bids.is_empty() && !s.asks.is_empty());
        assert_eq!(s.best_bid(), Some(Price::from_f64(99.0)));
        assert_eq!(s.best_ask(), Some(Price::from_f64(101.0)));
    }

    #[test]
    fn a_market_buy_lifts_the_offer_not_the_mid() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1000.0);
        let out = e.submit(1, 1, Side::Buy, OrderKind::Market, Qty::from_f64(1.0), TimeInForce::Ioc);
        assert!(!out.is_rejected());
        assert_eq!(out.fills.len(), 1);
        assert!(out.fills[0].price >= Price::from_f64(101.0), "filled at {}", out.fills[0].price);
    }

    #[test]
    fn reseeding_removes_stale_synthetic_depth() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1000.0);
        // Price gaps up. The old 101 offer must not still be available.
        e.update_market(
            1,
            2_000,
            Price::from_f64(199.0),
            Price::from_f64(201.0),
            Price::from_f64(200.0),
            Qty::from_f64(1000.0),
            true,
        );
        let s = e.book_snapshot(1, 20).unwrap();
        assert_eq!(s.best_ask(), Some(Price::from_f64(201.0)));
        let out = e.submit(1, 1, Side::Buy, OrderKind::Market, Qty::from_f64(1.0), TimeInForce::Ioc);
        assert!(out.fills[0].price >= Price::from_f64(201.0), "bought yesterday's price");
    }

    #[test]
    fn agents_can_trade_with_each_other_inside_the_spread() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1000.0);
        // Agent 1 posts a bid inside the spread; agent 2 hits it.
        let bid = e.submit(
            1,
            1,
            Side::Buy,
            OrderKind::Limit { price: Price::from_f64(100.0) },
            Qty::from_f64(1.0),
            TimeInForce::Gtc,
        );
        assert_eq!(bid.resting, Qty::from_f64(1.0));

        let hit = e.submit(
            2,
            1,
            Side::Sell,
            OrderKind::Limit { price: Price::from_f64(100.0) },
            Qty::from_f64(1.0),
            TimeInForce::Gtc,
        );
        assert_eq!(hit.fills.len(), 1);
        assert!(hit.fills[0].vs_agent, "this must be recorded as agent-vs-agent");
        assert_eq!(hit.fills[0].price, Price::from_f64(100.0), "no impact between real orders");
        assert_eq!(e.portfolio(1).unwrap().position(1).qty, Qty::from_f64(1.0));
        assert_eq!(e.portfolio(2).unwrap().position(1).qty, Qty::from_f64(-1.0));
    }

    #[test]
    fn a_closed_market_rejects_orders() {
        let mut e = engine();
        e.update_market(
            1,
            1_000,
            Price::from_f64(99.0),
            Price::from_f64(101.0),
            Price::from_f64(100.0),
            Qty::from_f64(1000.0),
            false,
        );
        let out = e.submit(1, 1, Side::Buy, OrderKind::Market, Qty::from_f64(1.0), TimeInForce::Ioc);
        assert!(matches!(out.rejected, Some(RejectReason::MarketClosed { .. })));
    }

    #[test]
    fn cash_enforcement_blocks_a_buy_the_agent_cannot_afford() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1_000_000.0);
        let out = e.submit(
            1,
            1,
            Side::Buy,
            OrderKind::Market,
            Qty::from_f64(10_000.0),
            TimeInForce::Ioc,
        );
        assert!(matches!(out.rejected, Some(RejectReason::InsufficientCash { .. })));
    }

    #[test]
    fn an_agent_cannot_cancel_another_agents_order() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1000.0);
        let mine = e.submit(
            1,
            1,
            Side::Buy,
            OrderKind::Limit { price: Price::from_f64(95.0) },
            Qty::from_f64(1.0),
            TimeInForce::Gtc,
        );
        assert!(!e.cancel(2, mine.order_id), "agent 2 must not cancel agent 1's order");
        assert!(e.cancel(1, mine.order_id));
    }

    #[test]
    fn a_round_trip_is_recorded_when_the_position_returns_to_flat() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1_000_000.0);
        e.submit(1, 1, Side::Buy, OrderKind::Market, Qty::from_f64(1.0), TimeInForce::Ioc);
        assert!(e.round_trips_for(1).is_empty(), "still open");

        e.update_market(
            1,
            2_000,
            Price::from_f64(119.0),
            Price::from_f64(121.0),
            Price::from_f64(120.0),
            Qty::from_f64(1_000_000.0),
            true,
        );
        e.submit(1, 1, Side::Sell, OrderKind::Market, Qty::from_f64(1.0), TimeInForce::Ioc);
        let rts = e.round_trips_for(1);
        assert_eq!(rts.len(), 1);
        assert!(rts[0].pnl.is_positive(), "bought ~101, sold ~119: {:?}", rts[0].pnl);
        assert!(!rts[0].forced_close);
    }

    #[test]
    fn scaling_out_in_clips_is_still_one_round_trip() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1_000_000.0);
        e.submit(1, 1, Side::Buy, OrderKind::Market, Qty::from_f64(3.0), TimeInForce::Ioc);
        for _ in 0..3 {
            e.submit(1, 1, Side::Sell, OrderKind::Market, Qty::from_f64(1.0), TimeInForce::Ioc);
        }
        assert_eq!(e.round_trips_for(1).len(), 1, "one position, one trade");
    }

    #[test]
    fn force_close_captures_a_position_still_open_at_the_end() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1_000_000.0);
        e.submit(1, 1, Side::Buy, OrderKind::Market, Qty::from_f64(1.0), TimeInForce::Ioc);
        e.update_market(
            1,
            2_000,
            Price::from_f64(149.0),
            Price::from_f64(151.0),
            Price::from_f64(150.0),
            Qty::from_f64(1_000_000.0),
            true,
        );
        e.force_close_all();
        let rts = e.round_trips_for(1);
        assert_eq!(rts.len(), 1);
        assert!(rts[0].forced_close);
        assert!(rts[0].pnl.is_positive());
    }

    #[test]
    fn binary_settlement_pays_holders_and_closes_the_market() {
        let instruments = vec![Instrument::event(1, "TEST-YES", 10_000)];
        let cfg = EngineConfig {
            fill_params: crate::fillmodel::FillModel::frictionless(),
            ..Default::default()
        };
        let mut e = SimEngine::new(instruments, cfg);
        e.register_agent(1, Notional::from_f64(1_000.0));
        e.update_market(
            1,
            1_000,
            Price::from_f64(0.39),
            Price::from_f64(0.41),
            Price::from_f64(0.40),
            Qty::from_f64(100_000.0),
            true,
        );
        e.submit(1, 1, Side::Buy, OrderKind::Market, Qty::from_f64(100.0), TimeInForce::Ioc);
        let cash_after_buy = e.portfolio(1).unwrap().cash;

        e.settle_binary(1, true);
        let pf = e.portfolio(1).unwrap();
        assert!(pf.position(1).is_flat());
        // 100 contracts resolving YES pay $100.
        assert_eq!(pf.cash, cash_after_buy + Notional::from_f64(100.0));
        assert_eq!(e.round_trips_for(1).len(), 1);
    }

    #[test]
    fn short_is_refused_on_an_instrument_that_forbids_it() {
        let instruments = vec![Instrument::event(1, "TEST-YES", 10_000)];
        let mut e = SimEngine::new(instruments, EngineConfig::default());
        e.register_agent(1, Notional::from_f64(1_000.0));
        e.update_market(
            1,
            1_000,
            Price::from_f64(0.39),
            Price::from_f64(0.41),
            Price::from_f64(0.40),
            Qty::from_f64(100_000.0),
            true,
        );
        let out = e.submit(1, 1, Side::Sell, OrderKind::Market, Qty::from_f64(10.0), TimeInForce::Ioc);
        assert!(matches!(out.rejected, Some(RejectReason::ShortNotPermitted { .. })));
    }

    #[test]
    fn halting_an_agent_pulls_all_of_its_quotes() {
        let mut e = engine();
        quote(&mut e, 99.0, 101.0, 1000.0);
        e.submit(1, 1, Side::Buy, OrderKind::Limit { price: Price::from_f64(95.0) }, Qty::from_f64(1.0), TimeInForce::Gtc);
        e.submit(1, 1, Side::Buy, OrderKind::Limit { price: Price::from_f64(94.0) }, Qty::from_f64(1.0), TimeInForce::Gtc);
        assert_eq!(e.halt_agent(1), 2);
        assert!(e.open_orders_for(1).is_empty());
    }
}
