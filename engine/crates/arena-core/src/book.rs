//! A limit order book with strict price-time priority.
//!
//! One book instance per instrument. This is the single place in the system
//! where a trade can come into existence — the backtest replay and the live
//! arena both push orders through here, which is what makes their results
//! comparable.

use crate::fixed::{Price, Qty};
use crate::instrument::InstrumentId;
use crate::order::{CancelReject, Order, OrderId, OrderKind, RestingOrder, Side, TimeInForce, Trade};
use crate::{AgentId, Ts};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, HashMap, VecDeque};

/// Aggregated quantity available at one price level.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct BookLevel {
    pub price: Price,
    pub qty: Qty,
    pub orders: u32,
}

/// A depth-limited view of the book, cheap to serialize to the frontend.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct BookSnapshot {
    pub instrument: InstrumentId,
    pub ts: Ts,
    pub bids: Vec<BookLevel>,
    pub asks: Vec<BookLevel>,
}

impl BookSnapshot {
    pub fn best_bid(&self) -> Option<Price> {
        self.bids.first().map(|l| l.price)
    }
    pub fn best_ask(&self) -> Option<Price> {
        self.asks.first().map(|l| l.price)
    }
    pub fn mid(&self) -> Option<Price> {
        match (self.best_bid(), self.best_ask()) {
            (Some(b), Some(a)) => Some(Price((b.raw() + a.raw()) / 2)),
            _ => None,
        }
    }
    pub fn spread(&self) -> Option<Price> {
        match (self.best_bid(), self.best_ask()) {
            (Some(b), Some(a)) => Some(a - b),
            _ => None,
        }
    }
}

/// Outcome of submitting an order.
#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct MatchResult {
    pub trades: Vec<Trade>,
    /// Quantity that came to rest in the book (zero for IOC/FOK/market).
    pub resting: Qty,
    /// Quantity that could not be filled and was not rested.
    pub cancelled: Qty,
    /// Resting orders removed by self-trade prevention.
    pub stp_cancelled: Vec<OrderId>,
}

impl MatchResult {
    pub fn filled_qty(&self) -> Qty {
        self.trades.iter().fold(Qty::ZERO, |a, t| a + t.qty)
    }

    /// Size-weighted average fill price, or `None` if nothing traded.
    pub fn avg_price(&self) -> Option<Price> {
        let filled = self.filled_qty();
        if filled.is_zero() {
            return None;
        }
        let notional: i128 = self
            .trades
            .iter()
            .map(|t| t.price.raw() as i128 * t.qty.raw() as i128)
            .sum();
        Some(Price((notional / filled.raw() as i128) as i64))
    }
}

#[derive(Debug, Clone, Default)]
pub struct OrderBook {
    instrument: InstrumentId,
    /// Keyed by price; best bid is the *last* key.
    bids: BTreeMap<Price, VecDeque<RestingOrder>>,
    /// Keyed by price; best ask is the *first* key.
    asks: BTreeMap<Price, VecDeque<RestingOrder>>,
    /// Where each live order sits, so cancellation is O(log n) rather than a scan.
    index: HashMap<OrderId, (Side, Price)>,
    seq: u64,
}

impl OrderBook {
    pub fn new(instrument: InstrumentId) -> Self {
        Self {
            instrument,
            ..Default::default()
        }
    }

    pub fn instrument(&self) -> InstrumentId {
        self.instrument
    }

    pub fn best_bid(&self) -> Option<Price> {
        self.bids.keys().next_back().copied()
    }

    pub fn best_ask(&self) -> Option<Price> {
        self.asks.keys().next().copied()
    }

    pub fn mid(&self) -> Option<Price> {
        match (self.best_bid(), self.best_ask()) {
            (Some(b), Some(a)) => Some(Price((b.raw() + a.raw()) / 2)),
            _ => None,
        }
    }

    pub fn spread(&self) -> Option<Price> {
        match (self.best_bid(), self.best_ask()) {
            (Some(b), Some(a)) => Some(a - b),
            _ => None,
        }
    }

    pub fn is_empty(&self) -> bool {
        self.bids.is_empty() && self.asks.is_empty()
    }

    pub fn live_order_count(&self) -> usize {
        self.index.len()
    }

    /// Total quantity resting on one side.
    pub fn total_qty(&self, side: Side) -> Qty {
        let levels = match side {
            Side::Buy => &self.bids,
            Side::Sell => &self.asks,
        };
        levels
            .values()
            .flat_map(|q| q.iter())
            .fold(Qty::ZERO, |a, o| a + o.remaining)
    }

    /// Submit an order, matching it against the opposite side and resting any
    /// remainder according to its time-in-force.
    pub fn submit(&mut self, order: &Order) -> MatchResult {
        let mut result = MatchResult::default();
        if !order.qty.is_positive() {
            return result;
        }

        // Fill-or-kill is decided before anything trades: walking the book and
        // then unwinding would be both slower and easy to get subtly wrong.
        if order.tif == TimeInForce::Fok
            && self.available_against(order.side, order.kind.limit_price(), order.agent_id)
                < order.qty
        {
            result.cancelled = order.qty;
            return result;
        }

        let mut remaining = order.qty;
        self.match_against(order, &mut remaining, &mut result);

        if remaining.is_positive() {
            match (order.tif, order.kind) {
                (TimeInForce::Gtc, OrderKind::Limit { price }) => {
                    self.rest(order, price, remaining);
                    result.resting = remaining;
                }
                // A market order can never rest, and IOC by definition does not.
                _ => result.cancelled = remaining,
            }
        }

        result
    }

    /// Quantity an aggressor of `side` could take at `limit` or better, ignoring
    /// its own resting orders (which self-trade prevention would remove rather
    /// than trade against).
    fn available_against(&self, side: Side, limit: Option<Price>, agent: AgentId) -> Qty {
        let book = match side {
            Side::Buy => &self.asks,
            Side::Sell => &self.bids,
        };
        let mut total = Qty::ZERO;
        let iter: Box<dyn Iterator<Item = (&Price, &VecDeque<RestingOrder>)>> = match side {
            Side::Buy => Box::new(book.iter()),
            Side::Sell => Box::new(book.iter().rev()),
        };
        for (price, level) in iter {
            if !crosses(side, *price, limit) {
                break;
            }
            total += level
                .iter()
                .filter(|o| o.agent_id != agent)
                .fold(Qty::ZERO, |a, o| a + o.remaining);
        }
        total
    }

    fn match_against(&mut self, order: &Order, remaining: &mut Qty, result: &mut MatchResult) {
        let limit = order.kind.limit_price();
        loop {
            if !remaining.is_positive() {
                break;
            }
            let Some(best) = (match order.side {
                Side::Buy => self.asks.keys().next().copied(),
                Side::Sell => self.bids.keys().next_back().copied(),
            }) else {
                break;
            };
            if !crosses(order.side, best, limit) {
                break;
            }

            let book = match order.side {
                Side::Buy => &mut self.asks,
                Side::Sell => &mut self.bids,
            };
            let level = book.get_mut(&best).expect("level exists");

            while remaining.is_positive() {
                let Some(maker) = level.front_mut() else { break };

                // Self-trade prevention: cancel the resting side rather than let
                // an agent trade with itself and fabricate volume. Cancelling the
                // maker (rather than skipping it) matches how most venues behave
                // and keeps the taker's price priority intact.
                if maker.agent_id == order.agent_id {
                    let stale = level.pop_front().expect("front exists");
                    self.index.remove(&stale.id);
                    result.stp_cancelled.push(stale.id);
                    continue;
                }

                let traded = (*remaining).min(maker.remaining);
                // Price improvement accrues to the aggressor: the trade happens
                // at the maker's resting price, not the taker's limit.
                result.trades.push(Trade {
                    ts: order.ts,
                    instrument: self.instrument,
                    price: maker.price,
                    qty: traded,
                    taker_order: order.id,
                    maker_order: maker.id,
                    taker_agent: order.agent_id,
                    maker_agent: maker.agent_id,
                    taker_side: order.side,
                });

                maker.remaining -= traded;
                *remaining -= traded;

                if maker.remaining.is_zero() {
                    let done = level.pop_front().expect("front exists");
                    self.index.remove(&done.id);
                }
            }

            if level.is_empty() {
                book.remove(&best);
            } else {
                // The level still has depth, so either the incoming order is
                // exhausted or every remaining maker is our own. Either way we
                // are done walking the book.
                break;
            }
        }
    }

    fn rest(&mut self, order: &Order, price: Price, qty: Qty) {
        self.seq += 1;
        let resting = RestingOrder {
            id: order.id,
            agent_id: order.agent_id,
            side: order.side,
            price,
            remaining: qty,
            original: order.qty,
            ts: order.ts,
            seq: self.seq,
        };
        let book = match order.side {
            Side::Buy => &mut self.bids,
            Side::Sell => &mut self.asks,
        };
        book.entry(price).or_default().push_back(resting);
        self.index.insert(order.id, (order.side, price));
    }

    pub fn cancel(&mut self, id: OrderId) -> Result<Qty, CancelReject> {
        let (side, price) = self.index.remove(&id).ok_or(CancelReject::UnknownOrder)?;
        let book = match side {
            Side::Buy => &mut self.bids,
            Side::Sell => &mut self.asks,
        };
        let level = book.get_mut(&price).ok_or(CancelReject::UnknownOrder)?;
        let pos = level
            .iter()
            .position(|o| o.id == id)
            .ok_or(CancelReject::UnknownOrder)?;
        let removed = level.remove(pos).expect("position valid");
        if level.is_empty() {
            book.remove(&price);
        }
        Ok(removed.remaining)
    }

    /// Cancel every live order belonging to one agent. Used when the risk layer
    /// halts an agent mid-session; leaving its quotes resting would let a halted
    /// agent keep accumulating fills.
    pub fn cancel_all_for_agent(&mut self, agent: AgentId) -> Vec<OrderId> {
        let ids: Vec<OrderId> = self
            .bids
            .values()
            .chain(self.asks.values())
            .flat_map(|l| l.iter())
            .filter(|o| o.agent_id == agent)
            .map(|o| o.id)
            .collect();
        for id in &ids {
            let _ = self.cancel(*id);
        }
        ids
    }

    /// Remove every order belonging to the synthetic liquidity provider. Called
    /// each tick before the book is reseeded from the live exchange feed, so
    /// stale synthetic depth never trades against a current-price order.
    pub fn clear_agent_levels(&mut self, agent: AgentId) {
        self.cancel_all_for_agent(agent);
    }

    pub fn snapshot(&self, depth: usize, ts: Ts) -> BookSnapshot {
        let fold = |level: &VecDeque<RestingOrder>, price: Price| BookLevel {
            price,
            qty: level.iter().fold(Qty::ZERO, |a, o| a + o.remaining),
            orders: level.len() as u32,
        };
        BookSnapshot {
            instrument: self.instrument,
            ts,
            bids: self
                .bids
                .iter()
                .rev()
                .take(depth)
                .map(|(p, l)| fold(l, *p))
                .collect(),
            asks: self
                .asks
                .iter()
                .take(depth)
                .map(|(p, l)| fold(l, *p))
                .collect(),
        }
    }

    /// Every live order for one agent, for position reconciliation and the
    /// `get_own_open_orders` agent tool.
    pub fn open_orders_for(&self, agent: AgentId) -> Vec<RestingOrder> {
        self.bids
            .values()
            .chain(self.asks.values())
            .flat_map(|l| l.iter())
            .filter(|o| o.agent_id == agent)
            .cloned()
            .collect()
    }
}

/// Would an aggressor on `side` accept trading at `price`?
#[inline]
fn crosses(side: Side, price: Price, limit: Option<Price>) -> bool {
    match (side, limit) {
        // A market order accepts any price the book offers.
        (_, None) => true,
        (Side::Buy, Some(l)) => price <= l,
        (Side::Sell, Some(l)) => price >= l,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use proptest::prelude::*;

    fn limit(id: OrderId, agent: AgentId, side: Side, price: f64, qty: f64) -> Order {
        Order {
            id,
            agent_id: agent,
            instrument: 1,
            side,
            kind: OrderKind::Limit {
                price: Price::from_f64(price),
            },
            qty: Qty::from_f64(qty),
            ts: id as i64,
            tif: TimeInForce::Gtc,
        }
    }

    fn market(id: OrderId, agent: AgentId, side: Side, qty: f64) -> Order {
        Order {
            id,
            agent_id: agent,
            instrument: 1,
            side,
            kind: OrderKind::Market,
            qty: Qty::from_f64(qty),
            ts: id as i64,
            tif: TimeInForce::Ioc,
        }
    }

    #[test]
    fn resting_orders_do_not_cross() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Buy, 100.0, 1.0));
        b.submit(&limit(2, 2, Side::Sell, 101.0, 1.0));
        assert_eq!(b.best_bid(), Some(Price::from_f64(100.0)));
        assert_eq!(b.best_ask(), Some(Price::from_f64(101.0)));
        assert_eq!(b.spread(), Some(Price::from_f64(1.0)));
    }

    #[test]
    fn aggressive_order_trades_at_maker_price() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Sell, 100.0, 2.0));
        // Buyer is willing to pay 105 but the resting ask is 100; the price
        // improvement belongs to the aggressor.
        let r = b.submit(&limit(2, 2, Side::Buy, 105.0, 1.0));
        assert_eq!(r.trades.len(), 1);
        assert_eq!(r.trades[0].price, Price::from_f64(100.0));
        assert_eq!(r.trades[0].qty, Qty::from_f64(1.0));
        assert_eq!(b.best_ask(), Some(Price::from_f64(100.0)));
    }

    #[test]
    fn time_priority_holds_within_a_price_level() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Sell, 100.0, 1.0));
        b.submit(&limit(2, 2, Side::Sell, 100.0, 1.0));
        let r = b.submit(&limit(3, 3, Side::Buy, 100.0, 1.0));
        assert_eq!(r.trades.len(), 1);
        assert_eq!(r.trades[0].maker_order, 1, "earliest order at the level fills first");
    }

    #[test]
    fn price_priority_beats_time_priority() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Sell, 101.0, 1.0)); // earlier but worse
        b.submit(&limit(2, 2, Side::Sell, 100.0, 1.0)); // later but better
        let r = b.submit(&limit(3, 3, Side::Buy, 105.0, 1.0));
        assert_eq!(r.trades[0].maker_order, 2);
    }

    #[test]
    fn market_order_walks_multiple_levels() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Sell, 100.0, 1.0));
        b.submit(&limit(2, 1, Side::Sell, 101.0, 1.0));
        b.submit(&limit(3, 1, Side::Sell, 102.0, 1.0));
        let r = b.submit(&market(4, 2, Side::Buy, 2.5));
        assert_eq!(r.trades.len(), 3);
        assert_eq!(r.filled_qty(), Qty::from_f64(2.5));
        // Sweeping the book costs more than the touch — this is the whole point
        // of simulating depth rather than filling everything at mid.
        assert!(r.avg_price().unwrap() > Price::from_f64(100.0));
    }

    #[test]
    fn market_order_with_empty_book_cancels() {
        let mut b = OrderBook::new(1);
        let r = b.submit(&market(1, 1, Side::Buy, 1.0));
        assert!(r.trades.is_empty());
        assert_eq!(r.cancelled, Qty::from_f64(1.0));
    }

    #[test]
    fn ioc_cancels_the_unfilled_remainder() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Sell, 100.0, 1.0));
        let mut o = limit(2, 2, Side::Buy, 100.0, 3.0);
        o.tif = TimeInForce::Ioc;
        let r = b.submit(&o);
        assert_eq!(r.filled_qty(), Qty::from_f64(1.0));
        assert_eq!(r.cancelled, Qty::from_f64(2.0));
        assert!(b.best_bid().is_none(), "IOC must never rest");
    }

    #[test]
    fn fok_is_all_or_nothing() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Sell, 100.0, 1.0));
        let mut o = limit(2, 2, Side::Buy, 100.0, 3.0);
        o.tif = TimeInForce::Fok;
        let r = b.submit(&o);
        assert!(r.trades.is_empty(), "insufficient depth means no fill at all");
        assert_eq!(r.cancelled, Qty::from_f64(3.0));
        assert_eq!(b.best_ask(), Some(Price::from_f64(100.0)), "book is untouched");
    }

    #[test]
    fn self_trade_prevention_cancels_the_resting_side() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 7, Side::Sell, 100.0, 1.0)); // agent 7 offers
        let r = b.submit(&limit(2, 7, Side::Buy, 100.0, 1.0)); // agent 7 bids
        assert!(r.trades.is_empty(), "an agent must not trade with itself");
        assert_eq!(r.stp_cancelled, vec![1]);
        assert_eq!(r.resting, Qty::from_f64(1.0));
    }

    #[test]
    fn cancel_removes_from_book_and_reports_remaining() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Buy, 100.0, 2.0));
        b.submit(&limit(2, 2, Side::Sell, 100.0, 0.5)); // partially fills order 1
        assert_eq!(b.cancel(1), Ok(Qty::from_f64(1.5)));
        assert!(b.best_bid().is_none());
        assert_eq!(b.cancel(1), Err(CancelReject::UnknownOrder));
    }

    #[test]
    fn cancel_all_for_agent_leaves_others_alone() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 5, Side::Buy, 99.0, 1.0));
        b.submit(&limit(2, 5, Side::Sell, 101.0, 1.0));
        b.submit(&limit(3, 6, Side::Buy, 98.0, 1.0));
        let cancelled = b.cancel_all_for_agent(5);
        assert_eq!(cancelled.len(), 2);
        assert_eq!(b.best_bid(), Some(Price::from_f64(98.0)));
        assert!(b.best_ask().is_none());
    }

    #[test]
    fn snapshot_aggregates_levels_in_priority_order() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, 1, Side::Buy, 99.0, 1.0));
        b.submit(&limit(2, 2, Side::Buy, 99.0, 2.0));
        b.submit(&limit(3, 3, Side::Buy, 98.0, 1.0));
        b.submit(&limit(4, 4, Side::Sell, 101.0, 5.0));
        let s = b.snapshot(10, 42);
        assert_eq!(s.bids[0].price, Price::from_f64(99.0));
        assert_eq!(s.bids[0].qty, Qty::from_f64(3.0));
        assert_eq!(s.bids[0].orders, 2);
        assert_eq!(s.bids[1].price, Price::from_f64(98.0));
        assert_eq!(s.mid(), Some(Price::from_f64(100.0)));
        assert_eq!(s.ts, 42);
    }

    #[test]
    fn agent_vs_agent_trades_are_distinguishable_from_seeded_liquidity() {
        let mut b = OrderBook::new(1);
        b.submit(&limit(1, crate::LIQUIDITY_AGENT, Side::Sell, 100.0, 1.0));
        b.submit(&limit(2, 9, Side::Sell, 100.0, 1.0));
        let r = b.submit(&market(3, 8, Side::Buy, 2.0));
        assert!(!r.trades[0].is_agent_vs_agent());
        assert!(r.trades[1].is_agent_vs_agent());
    }

    // --- invariants ---------------------------------------------------------

    proptest! {
        #![proptest_config(ProptestConfig::with_cases(300))]

        /// The book must never be crossed after any sequence of operations: a
        /// resting bid at or above a resting ask means we failed to match.
        #[test]
        fn book_never_crosses(ops in prop::collection::vec(
            (0u32..4, 90i64..110, 1i64..5, 0u32..3), 1..80
        )) {
            let mut b = OrderBook::new(1);
            for (i, (kind, price, qty, agent)) in ops.iter().enumerate() {
                let id = i as u64 + 1;
                let side = if kind % 2 == 0 { Side::Buy } else { Side::Sell };
                let o = if *kind < 2 {
                    limit(id, *agent, side, *price as f64, *qty as f64)
                } else {
                    market(id, *agent, side, *qty as f64)
                };
                b.submit(&o);
                if let (Some(bid), Some(ask)) = (b.best_bid(), b.best_ask()) {
                    prop_assert!(bid < ask, "crossed book: bid {bid} >= ask {ask}");
                }
            }
        }

        /// Every trade conserves quantity: what the taker received equals what
        /// the makers gave up, and no order ever trades more than its size.
        #[test]
        fn quantity_is_conserved(ops in prop::collection::vec(
            (0u32..4, 90i64..110, 1i64..5, 0u32..3), 1..80
        )) {
            let mut b = OrderBook::new(1);
            for (i, (kind, price, qty, agent)) in ops.iter().enumerate() {
                let id = i as u64 + 1;
                let side = if kind % 2 == 0 { Side::Buy } else { Side::Sell };
                let o = if *kind < 2 {
                    limit(id, *agent, side, *price as f64, *qty as f64)
                } else {
                    market(id, *agent, side, *qty as f64)
                };
                let r = b.submit(&o);
                prop_assert_eq!(r.filled_qty() + r.resting + r.cancelled, o.qty);
                for t in &r.trades {
                    prop_assert!(t.qty.is_positive());
                    prop_assert_ne!(t.taker_agent, t.maker_agent, "self-trade leaked through");
                }
            }
        }

        /// Cancelling every live order must empty the book exactly — no orphaned
        /// index entries, no levels left behind.
        #[test]
        fn cancelling_everything_empties_the_book(ops in prop::collection::vec(
            (0u32..2, 90i64..110, 1i64..5, 0u32..3), 1..60
        )) {
            let mut b = OrderBook::new(1);
            for (i, (kind, price, qty, agent)) in ops.iter().enumerate() {
                let side = if kind % 2 == 0 { Side::Buy } else { Side::Sell };
                b.submit(&limit(i as u64 + 1, *agent, side, *price as f64, *qty as f64));
            }
            for agent in 0..3 {
                b.cancel_all_for_agent(agent);
            }
            prop_assert!(b.is_empty(), "levels remain after cancelling all agents");
            prop_assert_eq!(b.live_order_count(), 0, "order index leaked entries");
        }
    }
}
