//! Rust reference implementations of the C++ kernels.
//!
//! These exist to be *disagreed with*. The differential tests in
//! `tests/differential.rs` drive both implementations with the same randomized
//! inputs and assert they agree to 1e-9. That catches the failure modes that
//! matter for an FFI boundary: struct field reordering, a slice length passed
//! wrong, a `float` where a `double` was meant, and any change to one side that
//! silently diverges from the other.
//!
//! They are also a usable pure-Rust fallback, which keeps `arena-core`'s tests
//! runnable without a C++ toolchain.

use crate::ffi::ffi::{FfiFillOutcome, FfiFillParams, FfiLevel, FfiMetrics, FfiMetricsParams};

const MILLIS_PER_YEAR: f64 = 365.0 * 24.0 * 60.0 * 60.0 * 1000.0;

#[inline]
fn sign_for(is_buy: bool) -> f64 {
    if is_buy {
        1.0
    } else {
        -1.0
    }
}

#[inline]
fn acceptable(is_buy: bool, price: f64, limit_price: f64) -> bool {
    if limit_price <= 0.0 {
        return true;
    }
    if is_buy {
        price <= limit_price
    } else {
        price >= limit_price
    }
}

pub fn latency_drift_frac(p: &FfiFillParams) -> f64 {
    if p.latency_ms <= 0.0 || p.volatility <= 0.0 {
        return 0.0;
    }
    p.volatility * (p.latency_ms / MILLIS_PER_YEAR).sqrt()
}

/// The most a single fill may be moved by market impact, as a fraction of price.
/// Mirrors `kMaxImpactFrac` in the C++ kernel; the differential test enforces
/// that they agree.
const MAX_IMPACT_FRAC: f64 = 0.25;

pub fn impact_frac(qty: f64, p: &FfiFillParams) -> f64 {
    if p.reference_volume <= 0.0 || p.impact_coef <= 0.0 || p.volatility <= 0.0 || qty <= 0.0 {
        return 0.0;
    }
    // See the C++ kernel for why both clamps exist: the square-root law is
    // calibrated for participation well under 1, and a near-zero-volume
    // interval otherwise produces an "impact" larger than the price.
    let participation = (qty / p.reference_volume).min(1.0);
    // De-annualise the volatility onto the interval the volume was measured
    // over; see the C++ kernel for why.
    let sigma = if p.periods_per_year > 1.0 {
        p.volatility / p.periods_per_year.sqrt()
    } else {
        p.volatility
    };
    let cost = p.impact_coef * sigma * participation.sqrt();
    cost.min(MAX_IMPACT_FRAC)
}

pub fn fill_against_ladder(
    levels: &[FfiLevel],
    is_buy: bool,
    qty: f64,
    limit_price: f64,
    p: &FfiFillParams,
) -> FfiFillOutcome {
    let empty = FfiFillOutcome {
        filled_qty: 0.0,
        avg_price: 0.0,
        fee: 0.0,
        slippage_bps: 0.0,
        unfilled_qty: qty,
    };
    if qty <= 0.0 || levels.is_empty() {
        return empty;
    }

    let reference = levels[0].price;

    let mut budget = qty;
    if p.participation_cap > 0.0 && p.reference_volume > 0.0 {
        budget = budget.min(p.participation_cap * p.reference_volume);
    }

    let mut notional = 0.0;
    let mut filled = 0.0;
    for level in levels {
        if filled >= budget {
            break;
        }
        if !acceptable(is_buy, level.price, limit_price) {
            break;
        }
        let take = (budget - filled).min(level.qty);
        if take <= 0.0 {
            continue;
        }
        notional += take * level.price;
        filled += take;
    }

    if filled <= 0.0 {
        return empty;
    }

    let mut avg = notional / filled;
    let adverse = impact_frac(filled, p) + latency_drift_frac(p);
    avg *= 1.0 + sign_for(is_buy) * adverse;

    if limit_price > 0.0 {
        avg = if is_buy {
            avg.min(limit_price)
        } else {
            avg.max(limit_price)
        };
    }

    FfiFillOutcome {
        filled_qty: filled,
        avg_price: avg,
        fee: (avg * filled).abs() * p.taker_fee_frac,
        slippage_bps: sign_for(is_buy) * (avg - reference) / reference * 10_000.0,
        unfilled_qty: qty - filled,
    }
}

pub fn fill_against_bar(
    is_buy: bool,
    qty: f64,
    limit_price: f64,
    reference_price: f64,
    p: &FfiFillParams,
) -> FfiFillOutcome {
    let empty = FfiFillOutcome {
        filled_qty: 0.0,
        avg_price: 0.0,
        fee: 0.0,
        slippage_bps: 0.0,
        unfilled_qty: qty,
    };
    if qty <= 0.0 || reference_price <= 0.0 {
        return empty;
    }

    let mut budget = qty;
    if p.participation_cap > 0.0 && p.reference_volume > 0.0 {
        budget = budget.min(p.participation_cap * p.reference_volume);
    }
    if budget <= 0.0 {
        return empty;
    }

    let adverse = p.half_spread_frac + impact_frac(budget, p) + latency_drift_frac(p);
    let price = reference_price * (1.0 + sign_for(is_buy) * adverse);

    if limit_price > 0.0 && !acceptable(is_buy, price, limit_price) {
        return empty;
    }

    FfiFillOutcome {
        filled_qty: budget,
        avg_price: price,
        fee: (price * budget).abs() * p.taker_fee_frac,
        slippage_bps: sign_for(is_buy) * (price - reference_price) / reference_price * 10_000.0,
        unfilled_qty: qty - budget,
    }
}

pub fn max_drawdown(equity: &[f64]) -> f64 {
    if equity.is_empty() {
        return 0.0;
    }
    let mut peak = equity[0];
    let mut worst = 0.0f64;
    for &e in equity {
        peak = peak.max(e);
        if peak > 0.0 {
            worst = worst.max((peak - e) / peak);
        }
    }
    worst
}

fn period_returns(equity: &[f64]) -> Vec<f64> {
    if equity.len() < 2 {
        return Vec::new();
    }
    equity
        .windows(2)
        .map(|w| if w[0] == 0.0 { 0.0 } else { w[1] / w[0] - 1.0 })
        .collect()
}

fn mean(v: &[f64]) -> f64 {
    if v.is_empty() {
        return 0.0;
    }
    v.iter().sum::<f64>() / v.len() as f64
}

fn stddev(v: &[f64], m: f64) -> f64 {
    if v.len() < 2 {
        return 0.0;
    }
    (v.iter().map(|x| (x - m).powi(2)).sum::<f64>() / (v.len() - 1) as f64).sqrt()
}

fn downside_dev(v: &[f64], target: f64) -> f64 {
    if v.len() < 2 {
        return 0.0;
    }
    (v.iter().map(|x| (x - target).min(0.0).powi(2)).sum::<f64>() / (v.len() - 1) as f64).sqrt()
}

pub fn compute_metrics(equity: &[f64], trade_pnl: &[f64], p: &FfiMetricsParams) -> FfiMetrics {
    let mut m = FfiMetrics {
        total_return: 0.0,
        cagr: 0.0,
        volatility: 0.0,
        sharpe: 0.0,
        sortino: 0.0,
        max_drawdown: 0.0,
        max_drawdown_duration_periods: 0.0,
        calmar: 0.0,
        win_rate: 0.0,
        profit_factor: 0.0,
        avg_win: 0.0,
        avg_loss: 0.0,
        best_trade: 0.0,
        worst_trade: 0.0,
        expectancy: 0.0,
        num_trades: trade_pnl.len() as i64,
        num_periods: equity.len() as i64,
    };
    if equity.len() < 2 {
        return m;
    }

    let start = equity[0];
    let end = equity[equity.len() - 1];
    if start != 0.0 {
        m.total_return = end / start - 1.0;
    }

    let rets = period_returns(equity);
    let ppy = if p.periods_per_year > 0.0 {
        p.periods_per_year
    } else {
        252.0
    };
    let years = rets.len() as f64 / ppy;

    if years > 0.0 && start > 0.0 {
        m.cagr = if end <= 0.0 {
            -1.0
        } else {
            (end / start).powf(1.0 / years) - 1.0
        };
    }

    let mu = mean(&rets);
    let sd = stddev(&rets, mu);
    m.volatility = sd * ppy.sqrt();

    let rf_period = if p.risk_free_rate != 0.0 {
        (1.0 + p.risk_free_rate).powf(1.0 / ppy) - 1.0
    } else {
        0.0
    };

    if sd > 0.0 {
        m.sharpe = (mu - rf_period) / sd * ppy.sqrt();
    }
    let dd = downside_dev(&rets, rf_period);
    if dd > 0.0 {
        m.sortino = (mu - rf_period) / dd * ppy.sqrt();
    }

    m.max_drawdown = max_drawdown(equity);

    {
        let mut peak = equity[0];
        let mut peak_idx = 0usize;
        let mut longest = 0.0f64;
        for (i, &e) in equity.iter().enumerate() {
            if e >= peak {
                peak = e;
                peak_idx = i;
            } else {
                longest = longest.max((i - peak_idx) as f64);
            }
        }
        m.max_drawdown_duration_periods = longest;
    }

    if m.max_drawdown > 0.0 {
        m.calmar = m.cagr / m.max_drawdown;
    }

    if !trade_pnl.is_empty() {
        let (mut gross_win, mut gross_loss, mut total) = (0.0, 0.0, 0.0);
        let (mut wins, mut losses) = (0i64, 0i64);
        let mut best = f64::NEG_INFINITY;
        let mut worst = f64::INFINITY;
        for &pnl in trade_pnl {
            total += pnl;
            best = best.max(pnl);
            worst = worst.min(pnl);
            if pnl > 0.0 {
                gross_win += pnl;
                wins += 1;
            } else if pnl < 0.0 {
                gross_loss += -pnl;
                losses += 1;
            }
        }
        let n = trade_pnl.len() as f64;
        m.win_rate = wins as f64 / n;
        m.avg_win = if wins > 0 { gross_win / wins as f64 } else { 0.0 };
        m.avg_loss = if losses > 0 {
            gross_loss / losses as f64
        } else {
            0.0
        };
        m.best_trade = best;
        m.worst_trade = worst;
        m.expectancy = total / n;
        m.profit_factor = if gross_loss > 0.0 {
            gross_win / gross_loss
        } else if gross_win > 0.0 {
            f64::INFINITY
        } else {
            0.0
        };
    }

    m
}
