//! Pre-trade risk checks.
//!
//! These rules exist in two places: here, applied by the backtest driver, and in
//! the Go orchestrator, applied to the live arena. Two implementations of the
//! same rules will drift unless something forces them not to, so the rule set is
//! specified by shared golden vectors in `schemas/fixtures/risk_vectors.json`,
//! and both implementations are tested against that same file. Adding a rule
//! means adding a vector, which means the other language fails until it agrees.
//!
//! The division of labour is deliberate: the *engine* rejects for mechanical
//! reasons (no liquidity, unknown instrument, size rounds to zero), while this
//! layer rejects for *policy* reasons. An agent must never be able to talk its
//! way past policy, which is why the check runs on the platform side of the
//! boundary and never inside the agent.

use serde::{Deserialize, Serialize};

/// The limits applied to one agent. Mirrors `RiskLimitsView` on the wire.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RiskLimits {
    pub max_position_notional: f64,
    pub max_gross_exposure: f64,
    pub max_order_notional: f64,
    pub max_orders_per_tick: u32,
    /// Equity may not fall this far below its running peak before the agent is
    /// halted for the remainder of the session.
    pub max_drawdown_frac: f64,
    /// A limit price further than this from mid is refused as a fat finger.
    pub price_collar_frac: f64,
    pub allow_short: bool,
    pub allowed_symbols: Vec<String>,
}

impl Default for RiskLimits {
    fn default() -> Self {
        Self {
            max_position_notional: 50_000.0,
            max_gross_exposure: 100_000.0,
            max_order_notional: 25_000.0,
            max_orders_per_tick: 5,
            max_drawdown_frac: 0.35,
            price_collar_frac: 0.10,
            allow_short: true,
            allowed_symbols: Vec::new(),
        }
    }
}

/// The state a check needs about the agent right now.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RiskState {
    pub equity: f64,
    /// Highest equity reached so far this session.
    pub peak_equity: f64,
    pub gross_exposure: f64,
    /// Signed position in the instrument being traded, in units.
    pub position_qty: f64,
    /// Orders this agent has already had accepted this tick.
    pub orders_this_tick: u32,
    pub halted: bool,
}

/// The order being checked.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ProposedOrder {
    pub symbol: String,
    /// "buy" or "sell".
    pub side: String,
    pub qty: f64,
    /// Reference price used to value the order — the touch on the side being
    /// taken, or mid for a limit order.
    pub reference_price: f64,
    pub mid_price: f64,
    #[serde(default)]
    pub limit_price: Option<f64>,
    pub market_open: bool,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "verdict", rename_all = "snake_case")]
pub enum RiskVerdict {
    Allow,
    /// Refused, with a machine-readable code and a human sentence for the feed.
    Reject { code: String, detail: String },
    /// Refused *and* the agent is halted for the rest of the session.
    Halt { code: String, detail: String },
}

impl RiskVerdict {
    pub fn is_allowed(&self) -> bool {
        matches!(self, RiskVerdict::Allow)
    }
    pub fn code(&self) -> &str {
        match self {
            RiskVerdict::Allow => "allow",
            RiskVerdict::Reject { code, .. } | RiskVerdict::Halt { code, .. } => code,
        }
    }
    pub fn detail(&self) -> String {
        match self {
            RiskVerdict::Allow => String::new(),
            RiskVerdict::Reject { detail, .. } | RiskVerdict::Halt { detail, .. } => detail.clone(),
        }
    }
}

fn reject(code: &str, detail: String) -> RiskVerdict {
    RiskVerdict::Reject {
        code: code.to_string(),
        detail,
    }
}

/// The drawdown kill-switch, evaluated independently of any order.
///
/// This has to be callable on its own: an agent that blows up and then simply
/// stops trading must still be halted and flattened. Checking drawdown only
/// when an order arrives would let the worst-behaved agents — the ones that
/// freeze after a loss — escape the limit entirely.
pub fn check_drawdown(limits: &RiskLimits, state: &RiskState) -> Option<RiskVerdict> {
    if limits.max_drawdown_frac <= 0.0 || state.peak_equity <= 0.0 {
        return None;
    }
    let dd = (state.peak_equity - state.equity) / state.peak_equity;
    if dd < limits.max_drawdown_frac {
        return None;
    }
    Some(RiskVerdict::Halt {
        code: "max_drawdown".into(),
        detail: format!(
            "drawdown {:.1}% reached the {:.1}% limit; agent halted",
            dd * 100.0,
            limits.max_drawdown_frac * 100.0
        ),
    })
}

/// Apply every check, in a fixed order.
///
/// The order matters and is part of the contract: the drawdown kill-switch is
/// evaluated first, so a blown-up agent gets one consistent reason rather than
/// whichever limit it happened to breach next.
pub fn check(limits: &RiskLimits, state: &RiskState, order: &ProposedOrder) -> RiskVerdict {
    if state.halted {
        return reject("halted", "agent is halted for this session".into());
    }

    // Kill-switch. Checked against peak equity, not starting equity: a strategy
    // that doubled and then gave back 40% has lost 40%, whatever its P&L says.
    if let Some(halt) = check_drawdown(limits, state) {
        return halt;
    }

    if !limits.allowed_symbols.is_empty() && !limits.allowed_symbols.contains(&order.symbol) {
        return reject(
            "symbol_not_allowed",
            format!("{} is not in this agent's universe", order.symbol),
        );
    }

    if !order.market_open {
        return reject(
            "market_closed",
            format!("{} is closed right now", order.symbol),
        );
    }

    if !(order.qty > 0.0) || !order.qty.is_finite() {
        return reject("invalid_qty", format!("quantity {} is not tradable", order.qty));
    }
    if !(order.reference_price > 0.0) || !order.reference_price.is_finite() {
        return reject(
            "no_price",
            format!("no usable price for {}", order.symbol),
        );
    }

    let is_buy = order.side.eq_ignore_ascii_case("buy");
    let signed_qty = if is_buy { order.qty } else { -order.qty };

    // Fat-finger collar on limit orders. An LLM that emits a price with a
    // misplaced decimal point should not be able to post it.
    if let Some(limit) = order.limit_price {
        if !(limit > 0.0) || !limit.is_finite() {
            return reject("invalid_limit", format!("limit price {limit} is not usable"));
        }
        if limits.price_collar_frac > 0.0 && order.mid_price > 0.0 {
            let away = (limit - order.mid_price).abs() / order.mid_price;
            if away > limits.price_collar_frac {
                return reject(
                    "price_collar",
                    format!(
                        "limit {:.4} is {:.1}% from mid {:.4}, outside the {:.1}% collar",
                        limit,
                        away * 100.0,
                        order.mid_price,
                        limits.price_collar_frac * 100.0
                    ),
                );
            }
        }
    }

    if state.orders_this_tick >= limits.max_orders_per_tick {
        return reject(
            "order_rate",
            format!(
                "already placed {} orders this tick (limit {})",
                state.orders_this_tick, limits.max_orders_per_tick
            ),
        );
    }

    let order_notional = order.qty * order.reference_price;
    if limits.max_order_notional > 0.0 && order_notional > limits.max_order_notional {
        return reject(
            "order_notional",
            format!(
                "order of ${order_notional:.2} exceeds the ${:.2} per-order limit",
                limits.max_order_notional
            ),
        );
    }

    let new_position = state.position_qty + signed_qty;

    if !limits.allow_short && new_position < 0.0 {
        return reject(
            "short_not_allowed",
            format!("this would leave a short position of {new_position:.4}"),
        );
    }

    let new_position_notional = new_position.abs() * order.reference_price;
    if limits.max_position_notional > 0.0 && new_position_notional > limits.max_position_notional {
        return reject(
            "position_notional",
            format!(
                "resulting position of ${new_position_notional:.2} exceeds the ${:.2} cap",
                limits.max_position_notional
            ),
        );
    }

    // Gross exposure is checked on the *change* this order makes to the
    // instrument's own exposure, so an order that reduces a position is never
    // blocked by an exposure limit it is helping to satisfy.
    let old_leg = state.position_qty.abs() * order.reference_price;
    let new_gross = state.gross_exposure - old_leg + new_position_notional;
    if limits.max_gross_exposure > 0.0 && new_gross > limits.max_gross_exposure {
        return reject(
            "gross_exposure",
            format!(
                "gross exposure would reach ${new_gross:.2}, over the ${:.2} cap",
                limits.max_gross_exposure
            ),
        );
    }

    RiskVerdict::Allow
}

#[cfg(test)]
mod tests {
    use super::*;

    fn limits() -> RiskLimits {
        RiskLimits {
            max_position_notional: 50_000.0,
            max_gross_exposure: 100_000.0,
            max_order_notional: 25_000.0,
            max_orders_per_tick: 3,
            max_drawdown_frac: 0.30,
            price_collar_frac: 0.10,
            allow_short: true,
            allowed_symbols: vec!["BTC-USD".into(), "ETH-USD".into()],
        }
    }

    fn state() -> RiskState {
        RiskState {
            equity: 100_000.0,
            peak_equity: 100_000.0,
            gross_exposure: 0.0,
            position_qty: 0.0,
            orders_this_tick: 0,
            halted: false,
        }
    }

    fn order(side: &str, qty: f64, price: f64) -> ProposedOrder {
        ProposedOrder {
            symbol: "BTC-USD".into(),
            side: side.into(),
            qty,
            reference_price: price,
            mid_price: price,
            limit_price: None,
            market_open: true,
        }
    }

    #[test]
    fn a_normal_order_is_allowed() {
        assert!(check(&limits(), &state(), &order("buy", 0.1, 60_000.0)).is_allowed());
    }

    #[test]
    fn an_oversized_order_is_rejected_by_notional() {
        let v = check(&limits(), &state(), &order("buy", 1.0, 60_000.0));
        assert_eq!(v.code(), "order_notional");
    }

    #[test]
    fn accumulating_into_a_position_hits_the_position_cap() {
        let mut s = state();
        // Already long $48k of BTC; another $12k order would exceed the $50k cap
        // even though the order itself is within the per-order limit.
        s.position_qty = 0.8;
        s.gross_exposure = 48_000.0;
        let v = check(&limits(), &s, &order("buy", 0.2, 60_000.0));
        assert_eq!(v.code(), "position_notional");
    }

    #[test]
    fn reducing_a_position_is_allowed_even_at_the_exposure_cap() {
        // This is the check that is easy to get wrong: an agent that is at its
        // gross-exposure limit must still be able to *close*.
        let mut s = state();
        s.position_qty = 0.8;
        s.gross_exposure = 100_000.0;
        let v = check(&limits(), &s, &order("sell", 0.4, 60_000.0));
        assert!(v.is_allowed(), "got {v:?}");
    }

    #[test]
    fn shorting_is_refused_when_disallowed() {
        let mut l = limits();
        l.allow_short = false;
        let v = check(&l, &state(), &order("sell", 0.1, 60_000.0));
        assert_eq!(v.code(), "short_not_allowed");
    }

    #[test]
    fn closing_a_long_is_fine_even_when_shorting_is_disallowed() {
        let mut l = limits();
        l.allow_short = false;
        let mut s = state();
        s.position_qty = 0.4;
        assert!(check(&l, &s, &order("sell", 0.4, 60_000.0)).is_allowed());
        // But overshooting into a short is not.
        assert_eq!(
            check(&l, &s, &order("sell", 0.41, 60_000.0)).code(),
            "short_not_allowed"
        );
    }

    #[test]
    fn the_per_order_cap_applies_to_closing_orders_too() {
        // A large position must be unwound in clips rather than one block. The
        // per-order cap is a fat-finger guard, and exempting "closing" orders
        // would let an agent evade it by first building a position.
        let mut s = state();
        s.position_qty = 1.0;
        s.gross_exposure = 60_000.0;
        assert_eq!(
            check(&limits(), &s, &order("sell", 1.0, 60_000.0)).code(),
            "order_notional"
        );
        assert!(check(&limits(), &s, &order("sell", 0.4, 60_000.0)).is_allowed());
    }

    #[test]
    fn a_fat_finger_limit_price_is_caught_by_the_collar() {
        let mut o = order("buy", 0.1, 60_000.0);
        // A misplaced decimal point: 600,000 instead of 60,000.
        o.limit_price = Some(600_000.0);
        assert_eq!(check(&limits(), &state(), &o).code(), "price_collar");
    }

    #[test]
    fn a_limit_price_inside_the_collar_passes() {
        let mut o = order("buy", 0.1, 60_000.0);
        o.limit_price = Some(59_000.0);
        assert!(check(&limits(), &state(), &o).is_allowed());
    }

    #[test]
    fn the_order_rate_limit_binds_within_a_tick() {
        let mut s = state();
        s.orders_this_tick = 3;
        assert_eq!(check(&limits(), &s, &order("buy", 0.01, 60_000.0)).code(), "order_rate");
    }

    #[test]
    fn a_symbol_outside_the_universe_is_refused() {
        let mut o = order("buy", 0.1, 60_000.0);
        o.symbol = "DOGE-USD".into();
        assert_eq!(check(&limits(), &state(), &o).code(), "symbol_not_allowed");
    }

    #[test]
    fn a_closed_market_is_refused() {
        let mut o = order("buy", 0.1, 60_000.0);
        o.market_open = false;
        assert_eq!(check(&limits(), &state(), &o).code(), "market_closed");
    }

    #[test]
    fn drawdown_halts_the_agent_rather_than_merely_rejecting() {
        let mut s = state();
        s.peak_equity = 100_000.0;
        s.equity = 65_000.0; // 35% down, past the 30% limit
        let v = check(&limits(), &s, &order("buy", 0.01, 60_000.0));
        assert!(matches!(v, RiskVerdict::Halt { .. }), "got {v:?}");
        assert_eq!(v.code(), "max_drawdown");
    }

    #[test]
    fn drawdown_is_measured_from_the_peak_not_the_start() {
        let mut s = state();
        // Doubled to 200k, then fell to 150k: that is a 25% drawdown, and with a
        // 30% limit the agent survives — but it is *not* judged on being up 50%.
        s.peak_equity = 200_000.0;
        s.equity = 150_000.0;
        assert!(check(&limits(), &s, &order("buy", 0.01, 60_000.0)).is_allowed());

        s.equity = 130_000.0; // 35% off the peak
        assert_eq!(check(&limits(), &s, &order("buy", 0.01, 60_000.0)).code(), "max_drawdown");
    }

    #[test]
    fn the_drawdown_switch_can_be_evaluated_without_an_order() {
        // The case that matters: an agent that blew up and then went quiet.
        let mut s = state();
        s.peak_equity = 100_000.0;
        s.equity = 60_000.0;
        assert!(check_drawdown(&limits(), &s).is_some());
        s.equity = 95_000.0;
        assert!(check_drawdown(&limits(), &s).is_none());
    }

    #[test]
    fn a_halted_agent_stays_rejected() {
        let mut s = state();
        s.halted = true;
        assert_eq!(check(&limits(), &s, &order("buy", 0.01, 60_000.0)).code(), "halted");
    }

    #[test]
    fn nonsense_numbers_from_a_hallucinating_agent_are_refused() {
        for qty in [0.0, -1.0, f64::NAN, f64::INFINITY] {
            let v = check(&limits(), &state(), &order("buy", qty, 60_000.0));
            assert_eq!(v.code(), "invalid_qty", "qty {qty} slipped through");
        }
    }
}
