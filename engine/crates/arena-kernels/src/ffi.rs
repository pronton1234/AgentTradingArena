//! The cxx bridge. Shared structs declared here are generated into
//! `arena-kernels/src/ffi.rs.h` for the C++ side to include.

#[cxx::bridge(namespace = "arena_ffi")]
pub mod ffi {
    /// One aggregated price level of a ladder.
    #[derive(Debug, Clone, Copy)]
    struct FfiLevel {
        price: f64,
        qty: f64,
    }

    /// Fill-model coefficients. Fractions, not basis points, except `latency_ms`.
    #[derive(Debug, Clone, Copy)]
    struct FfiFillParams {
        half_spread_frac: f64,
        impact_coef: f64,
        volatility: f64,
        taker_fee_frac: f64,
        maker_fee_frac: f64,
        latency_ms: f64,
        participation_cap: f64,
        reference_volume: f64,
        periods_per_year: f64,
    }

    #[derive(Debug, Clone, Copy)]
    struct FfiFillOutcome {
        filled_qty: f64,
        avg_price: f64,
        fee: f64,
        slippage_bps: f64,
        unfilled_qty: f64,
    }

    #[derive(Debug, Clone, Copy)]
    struct FfiMetricsParams {
        periods_per_year: f64,
        risk_free_rate: f64,
    }

    #[derive(Debug, Clone, Copy)]
    struct FfiMetrics {
        total_return: f64,
        cagr: f64,
        volatility: f64,
        sharpe: f64,
        sortino: f64,
        max_drawdown: f64,
        max_drawdown_duration_periods: f64,
        calmar: f64,
        win_rate: f64,
        profit_factor: f64,
        avg_win: f64,
        avg_loss: f64,
        best_trade: f64,
        worst_trade: f64,
        expectancy: f64,
        num_trades: i64,
        num_periods: i64,
    }

    unsafe extern "C++" {
        include!("arena/bridge.h");

        fn fill_against_ladder(
            levels: &[FfiLevel],
            is_buy: bool,
            qty: f64,
            limit_price: f64,
            params: &FfiFillParams,
        ) -> FfiFillOutcome;

        fn fill_against_bar(
            is_buy: bool,
            qty: f64,
            limit_price: f64,
            reference_price: f64,
            params: &FfiFillParams,
        ) -> FfiFillOutcome;

        fn compute_metrics(
            equity: &[f64],
            trade_pnl: &[f64],
            params: &FfiMetricsParams,
        ) -> FfiMetrics;

        fn max_drawdown(equity: &[f64]) -> f64;
        fn latency_drift_frac(params: &FfiFillParams) -> f64;
        fn impact_frac(qty: f64, params: &FfiFillParams) -> f64;
    }
}
