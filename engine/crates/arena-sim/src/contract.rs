//! The agent decision contract.
//!
//! This is the most important interface in the system: it is what Rust sends to
//! Python, what Go sends to Python, and what a third-party webhook agent will
//! eventually receive. It is defined once here, mirrored in `schemas/`, and
//! round-tripped against golden fixtures by every language's test suite.
//!
//! Two properties drive the design:
//!
//! * **Self-contained.** The request carries everything an agent needs to
//!   decide. In a backtest there is no Go service to call back into, so a
//!   contract that assumed callbacks would need a second, divergent path — and
//!   two decision paths is exactly how a backtest stops predicting live results.
//!
//! * **Symbols, not IDs, at the boundary.** Internally instruments are `u32`.
//!   An LLM reasons far better about `BTC-USD` than about instrument 3, and the
//!   translation is cheap.

use crate::indicators::Technicals;
use serde::{Deserialize, Serialize};

/// Whether this decision is being made against history or the live market.
/// Agents are allowed to behave differently — notably, to skip LLM calls on
/// most backtest bars — but the *engine* treats both identically.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Mode {
    Backtest,
    Live,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Quote {
    pub symbol: String,
    pub bid: f64,
    pub ask: f64,
    pub last: f64,
    pub volume: f64,
    /// Bid-ask spread as a fraction of mid. Agents that ignore this will be
    /// surprised by their fills.
    pub spread_frac: f64,
}

/// One OHLCV bar as the agent sees it.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct HistoryBar {
    pub ts: i64,
    pub open: f64,
    pub high: f64,
    pub low: f64,
    pub close: f64,
    pub volume: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct BookSide {
    pub price: f64,
    pub qty: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct BookView {
    pub symbol: String,
    pub bids: Vec<BookSide>,
    pub asks: Vec<BookSide>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PositionView {
    pub symbol: String,
    pub qty: f64,
    pub avg_price: f64,
    pub mark: f64,
    pub unrealized_pnl: f64,
    pub realized_pnl: f64,
    pub notional: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PortfolioView {
    pub cash: f64,
    pub equity: f64,
    pub starting_cash: f64,
    pub realized_pnl: f64,
    pub unrealized_pnl: f64,
    pub gross_exposure: f64,
    pub net_exposure: f64,
    pub fees_paid: f64,
    pub positions: Vec<PositionView>,
}

/// The agent's own trades, most recent last.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TradeView {
    pub ts: i64,
    pub symbol: String,
    pub side: String,
    pub qty: f64,
    pub price: f64,
    pub fee: f64,
    pub realized_pnl: f64,
    /// True when the counterparty was another competing agent rather than the
    /// book's seeded liquidity.
    #[serde(default)]
    pub vs_agent: bool,
}

/// The limits the platform will enforce. Sent to the agent so it can size
/// correctly rather than discovering the limit by being rejected — though the
/// platform enforces them regardless of what the agent does with this.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RiskLimitsView {
    pub max_position_notional: f64,
    pub max_gross_exposure: f64,
    pub max_order_notional: f64,
    pub max_orders_per_tick: u32,
    pub max_drawdown_frac: f64,
    pub price_collar_frac: f64,
    pub allow_short: bool,
    pub allowed_symbols: Vec<String>,
}

/// Metadata for an instrument the agent can trade.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct InstrumentView {
    pub symbol: String,
    pub class: String,
    pub settlement: String,
    pub tick_size: f64,
    pub lot_size: f64,
    pub venue: String,
    /// Whether the market is currently open. Equities and futures close; crypto
    /// does not. An agent that ignores this will have its orders rejected.
    pub is_open: bool,
    /// Whether a short position is permitted in this instrument.
    ///
    /// Per-instrument, and not the same thing as the agent's `allow_short`
    /// limit: you cannot short a Kalshi YES contract at all (you buy NO
    /// instead), however permissive the agent's own limits are. Without this in
    /// the bundle an agent has no way to know, and a market maker quoting two
    /// sides on an event contract simply has half its orders rejected on every
    /// tick — which is exactly what happened.
    #[serde(default = "default_shortable")]
    pub shortable: bool,
    /// For event contracts: the question being resolved and when.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub event_title: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub expiry: Option<i64>,
}

/// A public trade by another agent, if the session exposes them.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PublicTradeView {
    pub ts: i64,
    pub agent_name: String,
    pub symbol: String,
    pub side: String,
    pub qty: f64,
    pub price: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LeaderboardEntry {
    pub agent_name: String,
    pub equity: f64,
    pub return_frac: f64,
    pub sharpe: f64,
    pub max_drawdown: f64,
    pub num_trades: i64,
}

/// Everything an agent needs to make one decision.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DecisionRequest {
    pub session_id: String,
    pub agent_id: u32,
    pub agent_name: String,
    /// The agent's configured strategy graph: `momentum`, `contrarian`,
    /// `market_maker`, `event_binary`, or a user-registered variant.
    pub strategy: String,
    pub mode: Mode,
    /// Simulated or wall-clock time, nanoseconds since epoch.
    pub ts: i64,
    /// Monotonic decision counter within the session.
    pub tick: u64,
    pub instruments: Vec<InstrumentView>,
    pub quotes: Vec<Quote>,
    /// Recent bars per symbol, oldest first.
    pub history: Vec<(String, Vec<HistoryBar>)>,
    pub technicals: Vec<(String, Technicals)>,
    pub books: Vec<BookView>,
    /// One row per symbol in the universe, always.
    ///
    /// `history`, `technicals` and `books` cover only what the agent holds once
    /// the universe is large; this covers everything. Screening a universe and
    /// then looking closer at a shortlist is what makes choosing from hundreds
    /// of names fit inside a decision.
    #[serde(default)]
    pub screen: Vec<crate::screen::ScreenRow>,
    pub portfolio: PortfolioView,
    pub open_orders: Vec<OpenOrderView>,
    pub recent_trades: Vec<TradeView>,
    pub risk_limits: RiskLimitsView,
    #[serde(default)]
    pub public_trades: Vec<PublicTradeView>,
    #[serde(default)]
    pub leaderboard: Vec<LeaderboardEntry>,
    /// Notes the agent wrote about itself in earlier `reflect` steps. This is
    /// the agent's memory, and it is why agents visibly adapt over a session
    /// instead of behaving identically forever.
    #[serde(default)]
    pub strategy_notes: Vec<StrategyNote>,
    /// Whether the agent may spend an LLM call on this decision. Set false on
    /// most backtest bars so a two-year replay does not cost hundreds of
    /// dollars; always true in the live arena.
    pub allow_llm: bool,
    /// Free-form per-agent configuration: personality prompt, model choice,
    /// thresholds. Opaque to the engine.
    ///
    /// Defaults to an empty object rather than `null`: a JSON null here is a
    /// type error for any consumer that declared this a map, and the failure
    /// surfaces as a 422 on every single decision.
    #[serde(default = "empty_object")]
    pub config: serde_json::Value,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct OpenOrderView {
    pub order_id: u64,
    pub symbol: String,
    pub side: String,
    pub qty: f64,
    pub remaining: f64,
    pub price: f64,
    pub ts: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct StrategyNote {
    pub ts: i64,
    pub note: String,
    /// What the agent concluded the note was about, e.g. `momentum_failed`.
    #[serde(default)]
    pub tag: String,
}

/// One thing an agent wants to do.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Action {
    PlaceOrder {
        symbol: String,
        /// "buy" or "sell".
        side: String,
        qty: f64,
        /// "market" or "limit".
        #[serde(default = "default_order_type")]
        order_type: String,
        #[serde(default, skip_serializing_if = "Option::is_none")]
        limit_price: Option<f64>,
        #[serde(default, skip_serializing_if = "Option::is_none")]
        tif: Option<String>,
    },
    CancelOrder {
        order_id: u64,
    },
    /// Explicitly do nothing. Distinct from returning no actions at all: it
    /// records that the agent considered the market and declined, which is
    /// worth showing in the reasoning feed.
    Hold,
    /// Persist a note to the agent's own memory.
    WriteNote {
        note: String,
        #[serde(default)]
        tag: String,
    },
}

fn default_shortable() -> bool {
    true
}

fn empty_object() -> serde_json::Value {
    serde_json::Value::Object(Default::default())
}

fn default_order_type() -> String {
    "market".to_string()
}

/// The agent's explanation, streamed to the UI's reasoning feed.
///
/// Every field defaults. LLM-generated JSON omits fields routinely, and an
/// agent whose prose came back slightly malformed should still have its *orders*
/// executed — losing a decision because the explanation was missing a key would
/// be the tail wagging the dog.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Reasoning {
    /// One line: what the agent believes right now.
    pub thesis: String,
    /// A few sentences: why, in natural language.
    pub explanation: String,
    /// The agent's own confidence in [0, 1].
    #[serde(default)]
    pub confidence: f64,
    /// The numeric signals the decision rested on, for the UI to display
    /// alongside the prose. Keeping these separate from the explanation is what
    /// lets a viewer check whether the agent's words match its arithmetic.
    #[serde(default)]
    pub signals: serde_json::Value,
    /// Which graph node produced the final decision, for the reasoning feed.
    #[serde(default)]
    pub decided_by: String,
    /// True when an LLM was actually consulted for this decision.
    #[serde(default)]
    pub used_llm: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub model: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct DecisionResponse {
    #[serde(default)]
    pub actions: Vec<Action>,
    #[serde(default)]
    pub reasoning: Reasoning,
    /// How long the agent took. In the live arena a slow agent visibly misses
    /// price moves, and that latency is shown in the UI.
    #[serde(default)]
    pub latency_ms: f64,
    /// Set when the agent failed internally; the platform records it and the
    /// agent simply does not trade this tick.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

impl DecisionResponse {
    /// A response that does nothing, used when an agent errors or times out.
    pub fn hold(reason: &str) -> Self {
        Self {
            actions: vec![Action::Hold],
            reasoning: Reasoning {
                thesis: "no action".into(),
                explanation: reason.into(),
                decided_by: "platform".into(),
                ..Default::default()
            },
            ..Default::default()
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn actions_round_trip_through_json() {
        let actions = vec![
            Action::PlaceOrder {
                symbol: "BTC-USD".into(),
                side: "buy".into(),
                qty: 0.5,
                order_type: "limit".into(),
                limit_price: Some(65_000.0),
                tif: Some("gtc".into()),
            },
            Action::CancelOrder { order_id: 7 },
            Action::Hold,
            Action::WriteNote {
                note: "momentum faded".into(),
                tag: "reflect".into(),
            },
        ];
        let json = serde_json::to_string(&actions).unwrap();
        let back: Vec<Action> = serde_json::from_str(&json).unwrap();
        assert_eq!(back.len(), 4);
        assert!(matches!(back[1], Action::CancelOrder { order_id: 7 }));
    }

    #[test]
    fn order_type_defaults_to_market() {
        // Agents (and LLMs) omit fields. The default must be the safe, always
        // executable choice rather than a parse failure.
        let a: Action = serde_json::from_str(
            r#"{"type":"place_order","symbol":"BTC-USD","side":"buy","qty":1.0}"#,
        )
        .unwrap();
        match a {
            Action::PlaceOrder {
                order_type,
                limit_price,
                ..
            } => {
                assert_eq!(order_type, "market");
                assert!(limit_price.is_none());
            }
            _ => panic!("wrong variant"),
        }
    }

    #[test]
    fn an_unknown_action_type_is_a_parse_error_not_a_silent_hold() {
        // If an agent invents an action we do not support, we want to know,
        // not to silently drop it.
        let r: Result<Action, _> =
            serde_json::from_str(r#"{"type":"liquidate_everything"}"#);
        assert!(r.is_err());
    }

    #[test]
    fn a_response_with_only_reasoning_parses() {
        let r: DecisionResponse =
            serde_json::from_str(r#"{"reasoning":{"thesis":"waiting"}}"#).unwrap();
        assert!(r.actions.is_empty());
        assert_eq!(r.reasoning.thesis, "waiting");
        assert!(!r.reasoning.used_llm);
    }

    #[test]
    fn mode_serializes_lowercase_for_the_other_languages() {
        assert_eq!(serde_json::to_string(&Mode::Backtest).unwrap(), r#""backtest""#);
        assert_eq!(serde_json::to_string(&Mode::Live).unwrap(), r#""live""#);
    }
}
