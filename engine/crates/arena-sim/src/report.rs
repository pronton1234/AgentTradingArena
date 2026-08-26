//! Backtest results: the JSON the Go platform stores and the frontend charts.

use crate::engine::{FillRecord, RejectReason, RoundTrip, SimEngine};
use arena_core::{AgentId, Notional, Ts};
use arena_kernels::{FfiMetrics, FfiMetricsParams, Kernels};
use serde::{Deserialize, Serialize};

/// A serde-friendly mirror of the C++ metrics struct.
///
/// Infinities are mapped to `None` rather than serialized: `Infinity` is not
/// valid JSON, and a profit factor of infinity silently becoming `null` in
/// transit is exactly the kind of bug that shows up as a blank cell in the UI
/// three weeks later.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct MetricsView {
    pub total_return: f64,
    pub cagr: f64,
    pub volatility: f64,
    pub sharpe: f64,
    pub sortino: f64,
    pub max_drawdown: f64,
    pub max_drawdown_duration_periods: f64,
    pub calmar: f64,
    pub win_rate: f64,
    /// `None` when the strategy never had a losing trade.
    pub profit_factor: Option<f64>,
    pub avg_win: f64,
    pub avg_loss: f64,
    pub best_trade: f64,
    pub worst_trade: f64,
    pub expectancy: f64,
    pub num_trades: i64,
    pub num_periods: i64,
}

impl From<FfiMetrics> for MetricsView {
    fn from(m: FfiMetrics) -> Self {
        let finite = |v: f64| if v.is_finite() { v } else { 0.0 };
        Self {
            total_return: finite(m.total_return),
            cagr: finite(m.cagr),
            volatility: finite(m.volatility),
            sharpe: finite(m.sharpe),
            sortino: finite(m.sortino),
            max_drawdown: finite(m.max_drawdown),
            max_drawdown_duration_periods: finite(m.max_drawdown_duration_periods),
            calmar: finite(m.calmar),
            win_rate: finite(m.win_rate),
            profit_factor: m.profit_factor.is_finite().then_some(m.profit_factor),
            avg_win: finite(m.avg_win),
            avg_loss: finite(m.avg_loss),
            best_trade: if m.best_trade.is_finite() { m.best_trade } else { 0.0 },
            worst_trade: if m.worst_trade.is_finite() { m.worst_trade } else { 0.0 },
            expectancy: finite(m.expectancy),
            num_trades: m.num_trades,
            num_periods: m.num_periods,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EquityPoint {
    pub ts: Ts,
    pub equity: f64,
    pub cash: f64,
    pub gross_exposure: f64,
    /// Fraction below the running peak at this point.
    pub drawdown: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FillView {
    pub ts: Ts,
    pub symbol: String,
    pub side: String,
    pub qty: f64,
    pub price: f64,
    pub fee: f64,
    pub realized_pnl: f64,
    pub vs_agent: bool,
}

impl From<&FillRecord> for FillView {
    fn from(f: &FillRecord) -> Self {
        Self {
            ts: f.ts,
            symbol: f.symbol.clone(),
            side: if f.side == arena_core::Side::Buy {
                "buy".into()
            } else {
                "sell".into()
            },
            qty: f.qty.to_f64(),
            price: f.price.to_f64(),
            fee: f.fee.to_f64(),
            realized_pnl: f.realized_pnl.to_f64(),
            vs_agent: f.vs_agent,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RoundTripView {
    pub symbol: String,
    pub opened_ts: Ts,
    pub closed_ts: Ts,
    pub pnl: f64,
    pub fees: f64,
    pub forced_close: bool,
}

impl From<&RoundTrip> for RoundTripView {
    fn from(r: &RoundTrip) -> Self {
        Self {
            symbol: r.symbol.clone(),
            opened_ts: r.opened_ts,
            closed_ts: r.closed_ts,
            pnl: r.pnl.to_f64(),
            fees: r.fees.to_f64(),
            forced_close: r.forced_close,
        }
    }
}

/// One entry in the reasoning feed.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ReasoningEvent {
    pub ts: Ts,
    pub tick: u64,
    pub agent_id: AgentId,
    pub agent_name: String,
    pub thesis: String,
    pub explanation: String,
    pub confidence: f64,
    pub signals: serde_json::Value,
    pub decided_by: String,
    pub used_llm: bool,
    pub model: Option<String>,
    pub latency_ms: f64,
    /// Actions the agent asked for, rendered for display.
    pub actions: Vec<String>,
    /// Anything the platform refused, and why. Showing rejections in the same
    /// feed as the reasoning is what makes server-side risk enforcement legible
    /// rather than invisible.
    pub rejections: Vec<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AgentResult {
    pub agent_id: AgentId,
    pub agent_name: String,
    pub strategy: String,
    pub starting_cash: f64,
    pub final_equity: f64,
    pub metrics: MetricsView,
    pub equity_curve: Vec<EquityPoint>,
    pub fills: Vec<FillView>,
    pub round_trips: Vec<RoundTripView>,
    pub reasoning: Vec<ReasoningEvent>,
    /// Count of each rejection reason, so a strategy that is constantly bouncing
    /// off a limit is obvious at a glance.
    pub rejection_counts: Vec<(String, u32)>,
    /// How many of this agent's fills traded against another agent rather than
    /// the seeded book.
    pub agent_vs_agent_fills: u32,
    pub llm_calls: u32,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct BacktestResult {
    pub session_id: String,
    pub symbols: Vec<String>,
    pub interval: String,
    pub from_ts: Ts,
    pub to_ts: Ts,
    pub bars: usize,
    pub starting_cash: f64,
    pub agents: Vec<AgentResult>,
    /// Buy-and-hold, run through the identical fill model in its own engine so
    /// its market impact does not perturb the strategies it benchmarks.
    pub baseline: AgentResult,
    pub fill_model: crate::fillmodel::FillModel,
    pub elapsed_ms: f64,
}

impl BacktestResult {
    /// Agents ordered by total return, best first.
    pub fn ranked(&self) -> Vec<&AgentResult> {
        let mut v: Vec<&AgentResult> = self.agents.iter().collect();
        v.sort_by(|a, b| {
            b.metrics
                .total_return
                .partial_cmp(&a.metrics.total_return)
                .unwrap_or(std::cmp::Ordering::Equal)
        });
        v
    }

    /// Agents that beat buy-and-hold on total return.
    pub fn beat_baseline(&self) -> Vec<&AgentResult> {
        self.agents
            .iter()
            .filter(|a| a.metrics.total_return > self.baseline.metrics.total_return)
            .collect()
    }
}

/// Build an equity curve with running drawdown attached.
pub fn equity_curve(points: &[(Ts, f64, f64, f64)]) -> Vec<EquityPoint> {
    let mut peak = f64::NEG_INFINITY;
    points
        .iter()
        .map(|(ts, equity, cash, gross)| {
            peak = peak.max(*equity);
            EquityPoint {
                ts: *ts,
                equity: *equity,
                cash: *cash,
                gross_exposure: *gross,
                drawdown: if peak > 0.0 {
                    (peak - equity) / peak
                } else {
                    0.0
                },
            }
        })
        .collect()
}

/// Compute metrics for one agent from its equity curve and completed trades.
pub fn metrics_for(
    engine: &SimEngine,
    agent: AgentId,
    curve: &[EquityPoint],
    periods_per_year: f64,
) -> MetricsView {
    let equity: Vec<f64> = curve.iter().map(|p| p.equity).collect();
    // Trade P&L is net of fees: a strategy whose gross edge is smaller than its
    // costs has a losing trade, and the win rate should say so.
    let pnl: Vec<f64> = engine
        .round_trips_for(agent)
        .iter()
        .map(|r| (r.pnl - r.fees).to_f64())
        .collect();
    let params = FfiMetricsParams {
        periods_per_year,
        risk_free_rate: 0.0,
    };
    Kernels::cpp().compute_metrics(&equity, &pnl, &params).into()
}

pub fn describe_rejection(r: &RejectReason) -> String {
    match r {
        RejectReason::UnknownSymbol { symbol } => format!("unknown symbol {symbol}"),
        RejectReason::MarketClosed { symbol } => format!("{symbol} market closed"),
        RejectReason::ZeroQuantityAfterRounding => "size rounded to zero".into(),
        RejectReason::NoLiquidity => "no liquidity available".into(),
        RejectReason::ShortNotPermitted { symbol } => format!("cannot short {symbol}"),
        RejectReason::InsufficientCash {
            required,
            available,
        } => format!("needs ${required:.2}, has ${available:.2}"),
    }
}

/// Short label for grouping rejection counts.
pub fn rejection_kind(r: &RejectReason) -> &'static str {
    match r {
        RejectReason::UnknownSymbol { .. } => "unknown_symbol",
        RejectReason::MarketClosed { .. } => "market_closed",
        RejectReason::ZeroQuantityAfterRounding => "zero_qty",
        RejectReason::NoLiquidity => "no_liquidity",
        RejectReason::ShortNotPermitted { .. } => "short_not_permitted",
        RejectReason::InsufficientCash { .. } => "insufficient_cash",
    }
}

pub fn to_notional(v: f64) -> Notional {
    Notional::from_f64(v)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn drawdown_is_computed_against_the_running_peak() {
        let c = equity_curve(&[
            (1, 100.0, 100.0, 0.0),
            (2, 120.0, 100.0, 20.0),
            (3, 90.0, 90.0, 0.0),
            (4, 110.0, 110.0, 0.0),
        ]);
        assert_eq!(c[1].drawdown, 0.0);
        assert!((c[2].drawdown - 0.25).abs() < 1e-12);
        assert!((c[3].drawdown - (120.0 - 110.0) / 120.0).abs() < 1e-12);
    }

    #[test]
    fn infinite_profit_factor_becomes_none_not_invalid_json() {
        let m = FfiMetrics {
            profit_factor: f64::INFINITY,
            best_trade: f64::NEG_INFINITY,
            total_return: 0.5,
            cagr: 0.1,
            volatility: 0.2,
            sharpe: 1.0,
            sortino: 1.5,
            max_drawdown: 0.1,
            max_drawdown_duration_periods: 3.0,
            calmar: 1.0,
            win_rate: 1.0,
            avg_win: 10.0,
            avg_loss: 0.0,
            worst_trade: f64::INFINITY,
            expectancy: 10.0,
            num_trades: 2,
            num_periods: 10,
        };
        let v: MetricsView = m.into();
        assert!(v.profit_factor.is_none());
        assert_eq!(v.best_trade, 0.0);
        let json = serde_json::to_string(&v).unwrap();
        assert!(!json.contains("inf"), "JSON must not contain infinities: {json}");
        // And it must round-trip.
        let _: MetricsView = serde_json::from_str(&json).unwrap();
    }

    #[test]
    fn ranking_orders_by_return_and_baseline_comparison_works() {
        let mk = |name: &str, ret: f64| AgentResult {
            agent_id: 1,
            agent_name: name.into(),
            strategy: "s".into(),
            starting_cash: 100.0,
            final_equity: 100.0 * (1.0 + ret),
            metrics: MetricsView {
                total_return: ret,
                ..Default::default()
            },
            equity_curve: vec![],
            fills: vec![],
            round_trips: vec![],
            reasoning: vec![],
            rejection_counts: vec![],
            agent_vs_agent_fills: 0,
            llm_calls: 0,
        };
        let r = BacktestResult {
            session_id: "s".into(),
            symbols: vec![],
            interval: "1d".into(),
            from_ts: 0,
            to_ts: 1,
            bars: 1,
            starting_cash: 100.0,
            agents: vec![mk("a", 0.1), mk("b", 0.5), mk("c", -0.2)],
            baseline: mk("buy-and-hold", 0.2),
            fill_model: Default::default(),
            elapsed_ms: 0.0,
        };
        assert_eq!(r.ranked()[0].agent_name, "b");
        let beat: Vec<&str> = r.beat_baseline().iter().map(|a| a.agent_name.as_str()).collect();
        assert_eq!(beat, vec!["b"], "only b beat the 20% baseline");
    }
}
