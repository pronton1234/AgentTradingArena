//! The numerical kernels behind the arena: fill simulation and performance
//! metrics.
//!
//! Both are implemented in C++ (see `engine/cpp/`) and called across a `cxx`
//! FFI bridge, with equivalent Rust implementations in [`reference`] used as a
//! differential oracle in tests. Callers should use the [`Kernels`] facade
//! rather than either implementation directly.

pub mod ffi;
pub mod reference;

pub use ffi::ffi::{FfiFillOutcome, FfiFillParams, FfiLevel, FfiMetrics, FfiMetricsParams};

/// Which implementation to run. The C++ path is the default everywhere; the
/// Rust path exists so tests can compare, and so a build without a C++
/// toolchain still has working metrics.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum Backend {
    #[default]
    Cpp,
    Rust,
}

impl Default for FfiFillParams {
    fn default() -> Self {
        Self {
            // 5 bps half-spread: a realistic touch for liquid crypto majors.
            half_spread_frac: 0.0005,
            impact_coef: 0.5,
            volatility: 0.6,
            // Coinbase-style taker fee.
            taker_fee_frac: 0.0006,
            maker_fee_frac: 0.0002,
            latency_ms: 50.0,
            // No single order may take more than 5% of an interval's volume.
            participation_cap: 0.05,
            reference_volume: 0.0,
            // Daily crypto bars unless the caller says otherwise.
            periods_per_year: 365.0,
        }
    }
}

impl Default for FfiMetricsParams {
    fn default() -> Self {
        Self {
            periods_per_year: 365.0,
            risk_free_rate: 0.0,
        }
    }
}

/// Facade over the two backends.
#[derive(Debug, Clone, Copy, Default)]
pub struct Kernels {
    pub backend: Backend,
}

impl Kernels {
    pub fn cpp() -> Self {
        Self {
            backend: Backend::Cpp,
        }
    }

    pub fn rust() -> Self {
        Self {
            backend: Backend::Rust,
        }
    }

    pub fn fill_against_ladder(
        &self,
        levels: &[FfiLevel],
        is_buy: bool,
        qty: f64,
        limit_price: f64,
        params: &FfiFillParams,
    ) -> FfiFillOutcome {
        match self.backend {
            Backend::Cpp => ffi::ffi::fill_against_ladder(levels, is_buy, qty, limit_price, params),
            Backend::Rust => {
                reference::fill_against_ladder(levels, is_buy, qty, limit_price, params)
            }
        }
    }

    pub fn fill_against_bar(
        &self,
        is_buy: bool,
        qty: f64,
        limit_price: f64,
        reference_price: f64,
        params: &FfiFillParams,
    ) -> FfiFillOutcome {
        match self.backend {
            Backend::Cpp => {
                ffi::ffi::fill_against_bar(is_buy, qty, limit_price, reference_price, params)
            }
            Backend::Rust => {
                reference::fill_against_bar(is_buy, qty, limit_price, reference_price, params)
            }
        }
    }

    pub fn compute_metrics(
        &self,
        equity: &[f64],
        trade_pnl: &[f64],
        params: &FfiMetricsParams,
    ) -> FfiMetrics {
        match self.backend {
            Backend::Cpp => ffi::ffi::compute_metrics(equity, trade_pnl, params),
            Backend::Rust => reference::compute_metrics(equity, trade_pnl, params),
        }
    }

    /// Adverse price drift, as a fraction of price, expected while an order is
    /// in flight.
    pub fn latency_drift_frac(&self, params: &FfiFillParams) -> f64 {
        match self.backend {
            Backend::Cpp => ffi::ffi::latency_drift_frac(params),
            Backend::Rust => reference::latency_drift_frac(params),
        }
    }

    /// Square-root market-impact cost as a fraction of price.
    pub fn impact_frac(&self, qty: f64, params: &FfiFillParams) -> f64 {
        match self.backend {
            Backend::Cpp => ffi::ffi::impact_frac(qty, params),
            Backend::Rust => reference::impact_frac(qty, params),
        }
    }

    pub fn max_drawdown(&self, equity: &[f64]) -> f64 {
        match self.backend {
            Backend::Cpp => ffi::ffi::max_drawdown(equity),
            Backend::Rust => reference::max_drawdown(equity),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn params() -> FfiFillParams {
        FfiFillParams {
            impact_coef: 0.0,
            latency_ms: 0.0,
            taker_fee_frac: 0.0,
            participation_cap: 0.0,
            ..Default::default()
        }
    }

    #[test]
    fn buying_crosses_the_spread_upward() {
        let k = Kernels::cpp();
        let out = k.fill_against_bar(true, 1.0, 0.0, 100.0, &params());
        assert!(out.avg_price > 100.0, "a buy must pay above the reference");
        assert!(out.slippage_bps > 0.0);
    }

    #[test]
    fn selling_crosses_the_spread_downward() {
        let k = Kernels::cpp();
        let out = k.fill_against_bar(false, 1.0, 0.0, 100.0, &params());
        assert!(out.avg_price < 100.0, "a sell must receive below the reference");
        assert!(out.slippage_bps > 0.0, "slippage is signed as cost, not direction");
    }

    #[test]
    fn there_is_no_free_fill_at_mid() {
        // The single most important property of this kernel: no configuration
        // of a *market* order fills at the reference price.
        let k = Kernels::cpp();
        for &is_buy in &[true, false] {
            let out = k.fill_against_bar(is_buy, 1.0, 0.0, 100.0, &FfiFillParams::default());
            assert_ne!(out.avg_price, 100.0);
        }
    }

    #[test]
    fn walking_a_ladder_costs_more_than_the_touch() {
        let k = Kernels::cpp();
        let levels = [
            FfiLevel { price: 100.0, qty: 1.0 },
            FfiLevel { price: 101.0, qty: 1.0 },
            FfiLevel { price: 102.0, qty: 1.0 },
        ];
        let small = k.fill_against_ladder(&levels, true, 1.0, 0.0, &params());
        let large = k.fill_against_ladder(&levels, true, 3.0, 0.0, &params());
        assert_eq!(small.avg_price, 100.0);
        assert!((large.avg_price - 101.0).abs() < 1e-12);
        assert!(large.avg_price > small.avg_price);
    }

    #[test]
    fn a_limit_order_never_fills_through_its_limit() {
        let k = Kernels::cpp();
        let levels = [FfiLevel { price: 100.0, qty: 10.0 }];
        let p = FfiFillParams {
            impact_coef: 5.0,
            volatility: 2.0,
            reference_volume: 1.0,
            ..params()
        };
        // Impact this large would push the fill far above 100.5 if unclamped.
        let out = k.fill_against_ladder(&levels, true, 10.0, 100.5, &p);
        assert!(out.avg_price <= 100.5 + 1e-12, "got {}", out.avg_price);
    }

    #[test]
    fn participation_cap_produces_a_partial_fill() {
        let k = Kernels::cpp();
        let p = FfiFillParams {
            participation_cap: 0.1,
            reference_volume: 100.0,
            impact_coef: 0.0,
            latency_ms: 0.0,
            ..Default::default()
        };
        // Asking for 50 units of a 100-unit bar with a 10% cap gets 10.
        let out = k.fill_against_bar(true, 50.0, 0.0, 100.0, &p);
        assert_eq!(out.filled_qty, 10.0);
        assert_eq!(out.unfilled_qty, 40.0);
    }

    #[test]
    fn impact_grows_with_the_square_root_of_size() {
        let k = Kernels::cpp();
        let p = FfiFillParams {
            reference_volume: 10_000.0,
            impact_coef: 0.5,
            volatility: 0.6,
            participation_cap: 0.0,
            latency_ms: 0.0,
            half_spread_frac: 0.0,
            ..Default::default()
        };
        let a = k.fill_against_bar(true, 100.0, 0.0, 100.0, &p).avg_price - 100.0;
        let b = k.fill_against_bar(true, 400.0, 0.0, 100.0, &p).avg_price - 100.0;
        // 4x the size is 2x the cost, not 4x.
        assert!((b / a - 2.0).abs() < 1e-9, "ratio was {}", b / a);
    }

    #[test]
    fn impact_is_bounded_on_a_near_empty_interval() {
        // This shipped broken. A live session's first fills came back 6%
        // through the touch, because an 8-second bar with almost no volume
        // made the participation ratio enormous and the square-root law
        // extrapolated into nonsense.
        let k = Kernels::cpp();
        let p = FfiFillParams {
            half_spread_frac: 0.0,
            impact_coef: 0.5,
            volatility: 0.6,
            taker_fee_frac: 0.0,
            latency_ms: 0.0,
            participation_cap: 0.0,
            reference_volume: 0.0001,
            ..Default::default()
        };
        let out = k.fill_against_bar(true, 10.0, 0.0, 100.0, &p);
        assert!(
            out.avg_price <= 100.0 * 1.26,
            "impact was unbounded: filled at {}",
            out.avg_price
        );
    }

    #[test]
    fn participation_beyond_the_whole_interval_costs_no_more() {
        let k = Kernels::cpp();
        let p = FfiFillParams {
            impact_coef: 0.5,
            volatility: 0.05,
            half_spread_frac: 0.0,
            latency_ms: 0.0,
            taker_fee_frac: 0.0,
            participation_cap: 0.0,
            reference_volume: 100.0,
            ..Default::default()
        };
        let whole = k.fill_against_bar(true, 100.0, 0.0, 100.0, &p).avg_price;
        let tenfold = k.fill_against_bar(true, 1000.0, 0.0, 100.0, &p).avg_price;
        assert!((whole - tenfold).abs() < 1e-9, "{whole} vs {tenfold}");
    }

    #[test]
    fn impact_is_measured_in_the_intervals_own_units() {
        // The bug this guards: `volatility` is annualised and
        // `reference_volume` is one interval's, so multiplying them directly
        // overstates impact by sqrt(periods_per_year) — about 19x on daily bars
        // and over a thousand on 30-second ticks. A live session reported ~2%
        // slippage for consuming four-tenths of one percent of a day's volume.
        let k = Kernels::cpp();
        let base = FfiFillParams {
            half_spread_frac: 0.0,
            impact_coef: 0.5,
            volatility: 0.6,
            taker_fee_frac: 0.0,
            latency_ms: 0.0,
            participation_cap: 0.0,
            reference_volume: 40.0,
            periods_per_year: 365.0,
            maker_fee_frac: 0.0002,
        };
        let daily = k.fill_against_bar(false, 0.17, 0.0, 100.0, &base).avg_price;
        let daily_slip = (100.0 - daily) / 100.0;
        assert!(
            daily_slip < 0.005,
            "a 0.4% participation should cost well under 50bp, got {:.3}%",
            daily_slip * 100.0
        );

        // A 30-second interval has far less volatility than a day, so the same
        // participation costs less.
        let fast = FfiFillParams {
            periods_per_year: 365.0 * 24.0 * 120.0,
            ..base
        };
        let fast_price = k.fill_against_bar(false, 0.17, 0.0, 100.0, &fast).avg_price;
        assert!(
            fast_price > daily,
            "a 30s interval should cost less than a daily one: {fast_price} vs {daily}"
        );
    }

    #[test]
    fn metrics_of_a_flat_curve_are_zero_not_nan() {
        let k = Kernels::cpp();
        let m = k.compute_metrics(&[100.0; 50], &[], &FfiMetricsParams::default());
        assert_eq!(m.total_return, 0.0);
        assert_eq!(m.sharpe, 0.0);
        assert_eq!(m.max_drawdown, 0.0);
        assert!(!m.cagr.is_nan());
    }

    #[test]
    fn drawdown_is_measured_from_the_running_peak() {
        let k = Kernels::cpp();
        // Rises to 120, falls to 90: the drawdown is 25% from the peak, not 10%
        // from the start.
        assert!((k.max_drawdown(&[100.0, 120.0, 90.0, 110.0]) - 0.25).abs() < 1e-12);
    }

    #[test]
    fn profit_factor_is_infinite_when_nothing_lost() {
        let k = Kernels::cpp();
        let m = k.compute_metrics(&[100.0, 110.0], &[5.0, 5.0], &FfiMetricsParams::default());
        assert!(m.profit_factor.is_infinite());
        assert_eq!(m.win_rate, 1.0);
    }

    #[test]
    fn a_wiped_out_account_reports_minus_one_hundred_percent_not_nan() {
        let k = Kernels::cpp();
        let m = k.compute_metrics(&[100.0, 50.0, 0.0], &[], &FfiMetricsParams::default());
        assert_eq!(m.cagr, -1.0);
        assert_eq!(m.max_drawdown, 1.0);
        assert!(!m.cagr.is_nan());
    }
}
