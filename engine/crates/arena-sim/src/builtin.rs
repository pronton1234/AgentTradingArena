//! Deterministic stand-in strategies.
//!
//! These are **not** the graded agents — those are LangGraph graphs in
//! `agents/`, and they are what the arena actually runs. These exist so the
//! engine can be demoed, profiled and regression-tested with no Python process
//! and no network, and so a broken agent service is diagnosable ("does the
//! engine still trade with the built-ins?").
//!
//! They intentionally mirror the *thesis* of each Python graph, so a large
//! divergence between a built-in and its Python counterpart is a signal worth
//! investigating rather than a coincidence.

use crate::agent::AgentClient;
use crate::contract::{Action, DecisionRequest, DecisionResponse, Reasoning};
use serde_json::json;

pub struct BuiltinAgent {
    pub strategy: String,
}

impl BuiltinAgent {
    pub fn new(strategy: &str) -> Self {
        Self {
            strategy: strategy.to_string(),
        }
    }
}

/// Size a position as a fraction of equity, clamped to the risk limits the
/// platform published for this agent.
///
/// Clamping here rather than letting the order bounce is the difference between
/// an agent that trades and one whose every order is rejected. The limits are
/// in the decision bundle precisely so an agent can size correctly the first
/// time; the platform still enforces them regardless, but an agent that ignores
/// them simply never trades.
fn size_units(
    equity: f64,
    fraction: f64,
    price: f64,
    limits: &crate::contract::RiskLimitsView,
    current_qty: f64,
) -> f64 {
    if price <= 0.0 {
        return 0.0;
    }
    let mut notional = equity * fraction;
    if limits.max_order_notional > 0.0 {
        notional = notional.min(limits.max_order_notional);
    }
    // Leave headroom under the position cap, accounting for what is already held.
    if limits.max_position_notional > 0.0 {
        let held_notional = current_qty.abs() * price;
        let headroom = (limits.max_position_notional - held_notional).max(0.0);
        notional = notional.min(headroom);
    }
    // A hair under the limit: the fill price includes spread and impact, so
    // sizing exactly to the cap rounds into a rejection.
    (notional * 0.98 / price).max(0.0)
}

impl AgentClient for BuiltinAgent {
    fn decide(&self, req: &DecisionRequest) -> DecisionResponse {
        // Consider every open instrument and act on the strongest signal, rather
        // than always looking at whichever symbol happens to be first. With a
        // mixed universe the interesting behaviour is precisely that a momentum
        // agent and a contrarian agent pick *different* instruments.
        let open: Vec<(&crate::contract::Quote, &crate::indicators::Technicals)> = req
            .quotes
            .iter()
            .filter(|q| {
                req.instruments
                    .iter()
                    .any(|i| i.symbol == q.symbol && i.is_open)
            })
            .filter_map(|q| {
                req.technicals
                    .iter()
                    .find(|(s, _)| *s == q.symbol)
                    .map(|(_, t)| (q, t))
            })
            .collect();
        if open.is_empty() {
            return DecisionResponse::hold("no open market with usable history");
        }

        // Rank by the signal this strategy actually cares about.
        let best = open
            .iter()
            .max_by(|a, b| {
                let score = |t: &crate::indicators::Technicals| match self.strategy.as_str() {
                    "contrarian" => -t.zscore.unwrap_or(0.0),
                    "market_maker" => t.realized_vol.map(|v| -v).unwrap_or(0.0),
                    _ => t.momentum.unwrap_or(0.0),
                };
                score(a.1)
                    .partial_cmp(&score(b.1))
                    .unwrap_or(std::cmp::Ordering::Equal)
            })
            .copied()
            .expect("open is non-empty");
        let (quote, tech) = best;
        let symbol = quote.symbol.clone();

        let held = req
            .portfolio
            .positions
            .iter()
            .find(|p| p.symbol == symbol)
            .map(|p| p.qty)
            .unwrap_or(0.0);
        let equity = req.portfolio.equity;
        let price = if quote.last > 0.0 { quote.last } else { tech.last };
        let limits = &req.risk_limits;

        let (actions, thesis, explanation, signals) = match self.strategy.as_str() {
            "contrarian" => {
                let z = tech.zscore.unwrap_or(0.0);
                let sig = json!({ "zscore": z, "rsi": tech.rsi });
                if z < -1.5 && held <= 0.0 {
                    (
                        vec![buy(&symbol, size_units(equity, 0.25, price, limits, held))],
                        format!("{symbol} is {:.2} sigma below its mean", z.abs()),
                        "Stretched to the downside; fading the move back toward the mean.".into(),
                        sig,
                    )
                } else if z > 1.0 && held > 0.0 {
                    (
                        vec![sell(&symbol, held)],
                        format!("{symbol} has reverted to {z:.2} sigma"),
                        "The dislocation closed; taking the mean-reversion profit.".into(),
                        sig,
                    )
                } else {
                    (vec![Action::Hold], format!("{symbol} near fair value at {z:.2} sigma"),
                     "No dislocation large enough to fade.".into(), sig)
                }
            }
            "market_maker" => {
                // Quote both sides, skewed against inventory so the position
                // mean-reverts to flat rather than accumulating.
                let inventory_frac = if equity > 0.0 { held * price / equity } else { 0.0 };
                let skew = (inventory_frac * 2.0).clamp(-0.5, 0.5);
                // Quote *wider* than the prevailing touch. Sitting at the
                // touch means only ever being filled by the market moving
                // through you — the pure adverse-selection case, which loses
                // money. A real maker's edge comes from being paid to provide
                // liquidity, so the quote has to be worth crossing.
                let half = quote.spread_frac.max(0.001) * 1.5 + 0.002;
                let bid = price * (1.0 - half - half * skew);
                let ask = price * (1.0 + half - half * skew);
                let size = size_units(equity, 0.05, price, limits, held);

                // Pull the previous quotes before posting new ones. A market
                // maker that leaves stale orders resting is not quoting, it is
                // accumulating: every price move fills the side it left behind.
                let mut actions: Vec<Action> = req
                    .open_orders
                    .iter()
                    .filter(|o| o.symbol == symbol)
                    .map(|o| Action::CancelOrder { order_id: o.order_id })
                    .collect();
                if size > 0.0 {
                    // Stop adding to a side once inventory is lopsided; keep
                    // quoting the side that flattens it.
                    if inventory_frac < 0.25 {
                        actions.push(limit_buy(&symbol, size, bid));
                    }
                    if inventory_frac > -0.25 {
                        actions.push(limit_sell(&symbol, size, ask));
                    }
                }
                if actions.is_empty() {
                    actions.push(Action::Hold);
                }
                (
                    actions,
                    format!("quoting {symbol} {bid:.2} / {ask:.2}"),
                    format!(
                        "Capturing the spread with inventory skew {:.1}%.",
                        inventory_frac * 100.0
                    ),
                    json!({ "inventory_frac": inventory_frac, "skew": skew, "spread_frac": quote.spread_frac }),
                )
            }
            // Momentum is the default: trade with the trend, exit when it fades.
            _ => {
                let mom = tech.momentum.unwrap_or(0.0);
                let trend = tech.trend_strength.unwrap_or(0.0);
                let sig = json!({ "momentum": mom, "trend_strength": trend, "rsi": tech.rsi });
                if mom > 0.01 && trend > 0.0 && held <= 0.0 {
                    (
                        vec![buy(&symbol, size_units(equity, 0.30, price, limits, held))],
                        format!("{symbol} up {:.1}% with the fast average above the slow", mom * 100.0),
                        "Trend and momentum agree; taking the long side.".into(),
                        sig,
                    )
                } else if (mom < 0.0 || trend < 0.0) && held > 0.0 {
                    (
                        vec![sell(&symbol, held)],
                        format!("{symbol} momentum faded to {:.1}%", mom * 100.0),
                        "The trend that justified the position is gone; exiting.".into(),
                        sig,
                    )
                } else {
                    (vec![Action::Hold], format!("{symbol} trend unclear"),
                     "Waiting for the averages to agree.".into(), sig)
                }
            }
        };

        DecisionResponse {
            actions,
            reasoning: Reasoning {
                thesis,
                explanation,
                confidence: 0.5,
                signals,
                decided_by: format!("builtin:{}", self.strategy),
                used_llm: false,
                model: None,
            },
            latency_ms: 0.0,
            error: None,
        }
    }
}

fn buy(symbol: &str, qty: f64) -> Action {
    Action::PlaceOrder {
        symbol: symbol.into(),
        side: "buy".into(),
        qty,
        order_type: "market".into(),
        limit_price: None,
        tif: None,
    }
}

fn sell(symbol: &str, qty: f64) -> Action {
    Action::PlaceOrder {
        symbol: symbol.into(),
        side: "sell".into(),
        qty: qty.abs(),
        order_type: "market".into(),
        limit_price: None,
        tif: None,
    }
}

fn limit_buy(symbol: &str, qty: f64, price: f64) -> Action {
    Action::PlaceOrder {
        symbol: symbol.into(),
        side: "buy".into(),
        qty,
        order_type: "limit".into(),
        limit_price: Some(price),
        tif: Some("gtc".into()),
    }
}

fn limit_sell(symbol: &str, qty: f64, price: f64) -> Action {
    Action::PlaceOrder {
        symbol: symbol.into(),
        side: "sell".into(),
        qty,
        order_type: "limit".into(),
        limit_price: Some(price),
        tif: Some("gtc".into()),
    }
}
