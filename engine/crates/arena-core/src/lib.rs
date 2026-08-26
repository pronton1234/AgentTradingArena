//! Core domain types for the Agent Trading Arena engine.
//!
//! Everything price- and quantity-shaped inside the engine is fixed-point `i64`,
//! never `f64`. A 17,000-bar replay accumulates float error in ways that are
//! invisible until your P&L is quietly wrong; integers make the accounting exact
//! and make equality comparisons meaningful. Floats appear only at the JSON
//! boundary, where humans and JavaScript need them.

pub mod book;
pub mod fixed;
pub mod instrument;
pub mod order;
pub mod portfolio;

pub use book::{BookLevel, BookSnapshot, OrderBook};
pub use fixed::{Notional, Price, Qty, SCALE};
pub use instrument::{AssetClass, Instrument, InstrumentId, Settlement};
pub use order::{
    CancelReject, Order, OrderId, OrderKind, RestingOrder, Side, TimeInForce, Trade,
};
pub use portfolio::{Portfolio, Position};

/// Nanoseconds since the Unix epoch. The engine's only notion of time; in a
/// backtest it is advanced by the replayed data, live it is advanced by the
/// wall clock. The simulator cannot tell the difference, which is the point.
pub type Ts = i64;

/// Stable identifier for an agent, assigned by the Go platform layer.
pub type AgentId = u32;

/// The synthetic counterparty that provides exchange-derived liquidity in the
/// live arena. Agent-vs-agent fills are the interesting ones, so they are
/// distinguishable from fills against the book's seeded depth.
pub const LIQUIDITY_AGENT: AgentId = 0;
