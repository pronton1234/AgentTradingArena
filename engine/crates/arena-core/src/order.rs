//! Orders, resting orders and trades.

use crate::fixed::{Price, Qty};
use crate::instrument::InstrumentId;
use crate::{AgentId, Ts};
use serde::{Deserialize, Serialize};

pub type OrderId = u64;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Side {
    Buy,
    Sell,
}

impl Side {
    #[inline]
    pub fn opposite(self) -> Self {
        match self {
            Side::Buy => Side::Sell,
            Side::Sell => Side::Buy,
        }
    }

    /// +1 for buys, -1 for sells. Lets position math avoid branching.
    #[inline]
    pub fn sign(self) -> i64 {
        match self {
            Side::Buy => 1,
            Side::Sell => -1,
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "lowercase")]
pub enum OrderKind {
    Market,
    Limit { price: Price },
}

impl OrderKind {
    #[inline]
    pub fn limit_price(&self) -> Option<Price> {
        match self {
            OrderKind::Limit { price } => Some(*price),
            OrderKind::Market => None,
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum TimeInForce {
    /// Rest in the book until cancelled.
    #[default]
    Gtc,
    /// Fill what you can immediately, cancel the rest.
    Ioc,
    /// Fill entirely and immediately, or not at all.
    Fok,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Order {
    pub id: OrderId,
    pub agent_id: AgentId,
    pub instrument: InstrumentId,
    pub side: Side,
    pub kind: OrderKind,
    pub qty: Qty,
    pub ts: Ts,
    #[serde(default)]
    pub tif: TimeInForce,
}

/// An order sitting in the book with some quantity already filled.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RestingOrder {
    pub id: OrderId,
    pub agent_id: AgentId,
    pub side: Side,
    pub price: Price,
    /// Quantity still available to trade.
    pub remaining: Qty,
    /// Original order size, retained for reporting.
    pub original: Qty,
    pub ts: Ts,
    /// Monotonic arrival sequence. Two orders can share a timestamp when a
    /// backtest replays a bar; the sequence number breaks the tie so price-time
    /// priority stays a total order.
    pub seq: u64,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Trade {
    pub ts: Ts,
    pub instrument: InstrumentId,
    pub price: Price,
    pub qty: Qty,
    pub taker_order: OrderId,
    pub maker_order: OrderId,
    pub taker_agent: AgentId,
    pub maker_agent: AgentId,
    /// Side of the aggressor, which determines the sign of each party's position change.
    pub taker_side: Side,
}

impl Trade {
    /// True when both sides of this trade are competing agents rather than the
    /// book's seeded liquidity. Surfaced in the UI because agents affecting each
    /// other is the whole premise of the arena.
    pub fn is_agent_vs_agent(&self) -> bool {
        self.taker_agent != crate::LIQUIDITY_AGENT && self.maker_agent != crate::LIQUIDITY_AGENT
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum CancelReject {
    UnknownOrder,
    AlreadyFilled,
}
