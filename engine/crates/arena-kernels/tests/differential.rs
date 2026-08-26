//! Differential tests: the C++ kernels and the Rust reference implementations
//! must agree on every input.
//!
//! This is the safety net for the FFI boundary. A reordered struct field, a
//! slice length passed as bytes instead of elements, a `float` where a `double`
//! was intended — none of those produce a compile error, and all of them produce
//! plausible-looking wrong numbers. Randomized inputs across both paths catch
//! them, and catch any future edit to one side that forgets the other.

use approx::assert_relative_eq;
use arena_kernels::{FfiFillParams, FfiLevel, FfiMetricsParams, Kernels};
use proptest::prelude::*;

const TOL: f64 = 1e-9;

/// Compare two floats that may legitimately be infinite (profit factor) or
/// produced by different-but-equivalent orderings of the same arithmetic.
fn agree(a: f64, b: f64, what: &str) -> Result<(), TestCaseError> {
    if a.is_nan() || b.is_nan() {
        prop_assert!(a.is_nan() && b.is_nan(), "{what}: NaN mismatch {a} vs {b}");
        return Ok(());
    }
    if a.is_infinite() || b.is_infinite() {
        prop_assert_eq!(a, b, "{}: infinity mismatch", what);
        return Ok(());
    }
    let scale = a.abs().max(b.abs()).max(1.0);
    prop_assert!(
        (a - b).abs() <= TOL * scale,
        "{what}: C++ {a} vs Rust {b} (diff {})",
        (a - b).abs()
    );
    Ok(())
}

fn fill_params_strategy() -> impl Strategy<Value = FfiFillParams> {
    (
        0.0..0.01f64,      // half_spread_frac
        0.0..2.0f64,       // impact_coef
        0.0..3.0f64,       // volatility
        0.0..0.005f64,     // taker_fee_frac
        0.0..1000.0f64,    // latency_ms
        prop_oneof![Just(0.0), 0.001..1.0f64], // participation_cap
        prop_oneof![Just(0.0), 1.0..1e6f64],   // reference_volume
        // Every interval the platform actually uses, plus the degenerate
        // values, so the de-annualisation branch is exercised on both sides.
        prop_oneof![
            Just(0.0),
            Just(1.0),
            Just(252.0),
            Just(365.0),
            Just(8760.0),
            Just(1_051_200.0)
        ],
    )
        .prop_map(
            |(hs, ic, vol, fee, lat, cap, rv, ppy)| FfiFillParams {
                half_spread_frac: hs,
                impact_coef: ic,
                volatility: vol,
                taker_fee_frac: fee,
                maker_fee_frac: 0.0002,
                latency_ms: lat,
                participation_cap: cap,
                reference_volume: rv,
                periods_per_year: ppy,
            },
        )
}

/// Build a ladder sorted best-first for `is_buy`, as the kernel contract
/// requires: ascending price when taking the offer, descending when hitting the bid.
fn make_ladder(raw: &[(f64, f64)], is_buy: bool) -> Vec<FfiLevel> {
    let mut levels: Vec<FfiLevel> = raw
        .iter()
        .map(|(price, qty)| FfiLevel { price: *price, qty: *qty })
        .collect();
    levels.sort_by(|a, b| {
        if is_buy {
            a.price.partial_cmp(&b.price).unwrap()
        } else {
            b.price.partial_cmp(&a.price).unwrap()
        }
    });
    levels
}

proptest! {
    #![proptest_config(ProptestConfig::with_cases(400))]

    #[test]
    fn ladder_fills_agree(
        is_buy in any::<bool>(),
        qty in 0.0..500.0f64,
        use_limit in any::<bool>(),
        limit_mult in 0.5..1.5f64,
        params in fill_params_strategy(),
    ) {
        let levels = if is_buy {
            let mut v = vec![
                FfiLevel { price: 100.0, qty: 5.0 },
                FfiLevel { price: 101.0, qty: 10.0 },
                FfiLevel { price: 103.0, qty: 50.0 },
            ];
            v.sort_by(|a, b| a.price.partial_cmp(&b.price).unwrap());
            v
        } else {
            vec![
                FfiLevel { price: 100.0, qty: 5.0 },
                FfiLevel { price: 99.0, qty: 10.0 },
                FfiLevel { price: 97.0, qty: 50.0 },
            ]
        };
        let limit = if use_limit { 100.0 * limit_mult } else { 0.0 };

        let c = Kernels::cpp().fill_against_ladder(&levels, is_buy, qty, limit, &params);
        let r = Kernels::rust().fill_against_ladder(&levels, is_buy, qty, limit, &params);

        agree(c.filled_qty, r.filled_qty, "filled_qty")?;
        agree(c.avg_price, r.avg_price, "avg_price")?;
        agree(c.fee, r.fee, "fee")?;
        agree(c.slippage_bps, r.slippage_bps, "slippage_bps")?;
        agree(c.unfilled_qty, r.unfilled_qty, "unfilled_qty")?;
    }

    #[test]
    fn ladder_fills_agree_on_random_ladders(
        is_buy in any::<bool>(),
        qty in 0.0..500.0f64,
        params in fill_params_strategy(),
        raw in prop::collection::vec((1.0..1000.0f64, 0.01..100.0f64), 1..12),
    ) {
        let levels = make_ladder(&raw, is_buy);

        let c = Kernels::cpp().fill_against_ladder(&levels, is_buy, qty, 0.0, &params);
        let r = Kernels::rust().fill_against_ladder(&levels, is_buy, qty, 0.0, &params);
        agree(c.filled_qty, r.filled_qty, "filled_qty")?;
        agree(c.avg_price, r.avg_price, "avg_price")?;
        agree(c.slippage_bps, r.slippage_bps, "slippage_bps")?;
        agree(c.unfilled_qty, r.unfilled_qty, "unfilled_qty")?;
    }

    #[test]
    fn bar_fills_agree(
        is_buy in any::<bool>(),
        qty in 0.0..500.0f64,
        reference in 0.01..100_000.0f64,
        use_limit in any::<bool>(),
        limit_mult in 0.9..1.1f64,
        params in fill_params_strategy(),
    ) {
        let limit = if use_limit { reference * limit_mult } else { 0.0 };
        let c = Kernels::cpp().fill_against_bar(is_buy, qty, limit, reference, &params);
        let r = Kernels::rust().fill_against_bar(is_buy, qty, limit, reference, &params);

        agree(c.filled_qty, r.filled_qty, "filled_qty")?;
        agree(c.avg_price, r.avg_price, "avg_price")?;
        agree(c.fee, r.fee, "fee")?;
        agree(c.slippage_bps, r.slippage_bps, "slippage_bps")?;
        agree(c.unfilled_qty, r.unfilled_qty, "unfilled_qty")?;
    }

    #[test]
    fn metrics_agree(
        equity in prop::collection::vec(1.0..1e6f64, 0..300),
        trades in prop::collection::vec(-5000.0..5000.0f64, 0..200),
        ppy in prop_oneof![Just(252.0), Just(365.0), Just(8760.0)],
        rf in 0.0..0.10f64,
    ) {
        let params = FfiMetricsParams { periods_per_year: ppy, risk_free_rate: rf };
        let c = Kernels::cpp().compute_metrics(&equity, &trades, &params);
        let r = Kernels::rust().compute_metrics(&equity, &trades, &params);

        agree(c.total_return, r.total_return, "total_return")?;
        agree(c.cagr, r.cagr, "cagr")?;
        agree(c.volatility, r.volatility, "volatility")?;
        agree(c.sharpe, r.sharpe, "sharpe")?;
        agree(c.sortino, r.sortino, "sortino")?;
        agree(c.max_drawdown, r.max_drawdown, "max_drawdown")?;
        agree(c.max_drawdown_duration_periods, r.max_drawdown_duration_periods, "dd_duration")?;
        agree(c.calmar, r.calmar, "calmar")?;
        agree(c.win_rate, r.win_rate, "win_rate")?;
        agree(c.profit_factor, r.profit_factor, "profit_factor")?;
        agree(c.avg_win, r.avg_win, "avg_win")?;
        agree(c.avg_loss, r.avg_loss, "avg_loss")?;
        agree(c.expectancy, r.expectancy, "expectancy")?;
        prop_assert_eq!(c.num_trades, r.num_trades);
        prop_assert_eq!(c.num_periods, r.num_periods);
    }

    #[test]
    fn max_drawdown_agrees(equity in prop::collection::vec(0.0..1e6f64, 0..500)) {
        agree(
            Kernels::cpp().max_drawdown(&equity),
            Kernels::rust().max_drawdown(&equity),
            "max_drawdown",
        )?;
    }
}

// --- properties that must hold regardless of implementation -----------------

proptest! {
    #![proptest_config(ProptestConfig::with_cases(300))]

    /// A market buy never fills below the reference price and a market sell
    /// never fills above it. If this ever fails, some strategy is being handed
    /// free money.
    #[test]
    fn slippage_is_never_favourable(
        is_buy in any::<bool>(),
        qty in 0.01..100.0f64,
        reference in 1.0..10_000.0f64,
        params in fill_params_strategy(),
    ) {
        let out = Kernels::cpp().fill_against_bar(is_buy, qty, 0.0, reference, &params);
        if out.filled_qty > 0.0 {
            if is_buy {
                prop_assert!(out.avg_price >= reference - 1e-9);
            } else {
                prop_assert!(out.avg_price <= reference + 1e-9);
            }
            prop_assert!(out.slippage_bps >= -1e-9);
        }
    }

    /// Filling more can never be cheaper per unit than filling less.
    #[test]
    fn cost_is_monotonic_in_size(
        is_buy in any::<bool>(),
        small in 0.01..10.0f64,
        extra in 0.01..100.0f64,
        reference in 1.0..10_000.0f64,
    ) {
        let params = FfiFillParams {
            participation_cap: 0.0,
            reference_volume: 1000.0,
            ..Default::default()
        };
        let k = Kernels::cpp();
        let a = k.fill_against_bar(is_buy, small, 0.0, reference, &params);
        let b = k.fill_against_bar(is_buy, small + extra, 0.0, reference, &params);
        if is_buy {
            prop_assert!(b.avg_price >= a.avg_price - 1e-9);
        } else {
            prop_assert!(b.avg_price <= a.avg_price + 1e-9);
        }
    }

    /// Impact is bounded however absurd the inputs. An unbounded square-root
    /// term on a near-empty interval produced fills several percent through the
    /// touch in a real session.
    #[test]
    fn impact_is_always_bounded(
        qty in 0.0..1e6f64,
        params in fill_params_strategy(),
    ) {
        let cpp = Kernels::cpp().impact_frac(qty, &params);
        let rust = Kernels::rust().impact_frac(qty, &params);
        agree(cpp, rust, "impact_frac")?;
        prop_assert!((0.0..=0.25 + 1e-12).contains(&cpp), "impact {cpp} out of range");
    }

    /// Metrics must never produce NaN, whatever the equity curve looks like. A
    /// NaN Sharpe silently sorts to the bottom of a leaderboard and looks like a
    /// bad strategy rather than a bug.
    #[test]
    fn metrics_are_never_nan(
        equity in prop::collection::vec(0.0..1e6f64, 0..200),
        trades in prop::collection::vec(-1000.0..1000.0f64, 0..100),
    ) {
        let m = Kernels::cpp().compute_metrics(&equity, &trades, &FfiMetricsParams::default());
        for (name, v) in [
            ("total_return", m.total_return), ("cagr", m.cagr),
            ("volatility", m.volatility), ("sharpe", m.sharpe),
            ("sortino", m.sortino), ("max_drawdown", m.max_drawdown),
            ("calmar", m.calmar), ("win_rate", m.win_rate),
            ("expectancy", m.expectancy),
        ] {
            prop_assert!(!v.is_nan(), "{} was NaN", name);
        }
    }

    /// Drawdown is a fraction: always in [0, 1] for a non-negative curve.
    #[test]
    fn drawdown_is_a_fraction(equity in prop::collection::vec(0.0..1e6f64, 1..200)) {
        let dd = Kernels::cpp().max_drawdown(&equity);
        prop_assert!((0.0..=1.0).contains(&dd), "drawdown {dd} out of range");
    }
}
