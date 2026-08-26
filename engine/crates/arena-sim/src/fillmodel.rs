//! Serializable configuration for the fill model.
//!
//! The FFI struct the C++ kernel expects cannot derive serde (cxx owns its
//! definition), and it should not: a config file wants documented, named,
//! human-scaled units — basis points, not fractions — while the kernel wants
//! whatever is cheapest to compute with. This type is the boundary between
//! those two concerns.

use arena_kernels::FfiFillParams;
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Copy, Serialize, Deserialize)]
#[serde(default)]
pub struct FillModel {
    /// Half the bid-ask spread, in basis points of price.
    pub half_spread_bps: f64,
    /// Coefficient on the square-root impact term.
    pub impact_coef: f64,
    /// Annualised volatility used by the impact and latency terms.
    pub volatility: f64,
    /// Taker fee in basis points.
    pub taker_fee_bps: f64,
    /// Maker fee in basis points; negative for a rebate.
    pub maker_fee_bps: f64,
    /// Simulated order-to-exchange latency.
    pub latency_ms: f64,
    /// Largest fraction of an interval's volume one order may consume.
    pub participation_cap: f64,
    /// How many bars make a year: 365 for daily crypto, 252 for daily equities,
    /// 1,051,200 for 30-second live ticks.
    ///
    /// The impact model needs this to put `volatility` (annualised) and the
    /// interval's volume in the same units.
    pub periods_per_year: f64,
}

impl Default for FillModel {
    fn default() -> Self {
        // Calibrated loosely to liquid crypto majors on a retail taker account.
        Self {
            half_spread_bps: 5.0,
            impact_coef: 0.5,
            volatility: 0.6,
            taker_fee_bps: 6.0,
            maker_fee_bps: 2.0,
            latency_ms: 50.0,
            participation_cap: 0.05,
            periods_per_year: 365.0,
        }
    }
}

impl FillModel {
    /// A deliberately frictionless model. Only for tests that need to isolate
    /// book mechanics — never a default, because a backtest run this way
    /// produces numbers that mean nothing.
    pub fn frictionless() -> Self {
        Self {
            half_spread_bps: 0.0,
            impact_coef: 0.0,
            volatility: 0.0,
            taker_fee_bps: 0.0,
            maker_fee_bps: 0.0,
            latency_ms: 0.0,
            participation_cap: 0.0,
            periods_per_year: 365.0,
        }
    }

    /// Wider spreads, higher fees: US equities through a retail broker.
    pub fn equities() -> Self {
        Self {
            half_spread_bps: 1.0,
            impact_coef: 0.4,
            volatility: 0.25,
            taker_fee_bps: 0.0,
            maker_fee_bps: 0.0,
            latency_ms: 100.0,
            participation_cap: 0.02,
            periods_per_year: 252.0,
        }
    }

    /// Event contracts: wide spreads, thin books, no percentage fee.
    pub fn event_markets() -> Self {
        Self {
            half_spread_bps: 100.0,
            impact_coef: 0.8,
            volatility: 0.8,
            taker_fee_bps: 0.0,
            maker_fee_bps: 0.0,
            latency_ms: 200.0,
            participation_cap: 0.10,
            periods_per_year: 365.0,
        }
    }

    /// Convert to the kernel's parameter struct. `reference_volume` is supplied
    /// per interval by the caller, since it changes every bar.
    pub fn to_ffi(&self, reference_volume: f64) -> FfiFillParams {
        FfiFillParams {
            half_spread_frac: self.half_spread_bps / 10_000.0,
            impact_coef: self.impact_coef,
            volatility: self.volatility,
            taker_fee_frac: self.taker_fee_bps / 10_000.0,
            maker_fee_frac: self.maker_fee_bps / 10_000.0,
            latency_ms: self.latency_ms,
            participation_cap: self.participation_cap,
            reference_volume,
            periods_per_year: self.periods_per_year,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn basis_points_convert_to_fractions() {
        let ffi = FillModel::default().to_ffi(1000.0);
        assert!((ffi.half_spread_frac - 0.0005).abs() < 1e-12);
        assert!((ffi.taker_fee_frac - 0.0006).abs() < 1e-12);
        assert_eq!(ffi.reference_volume, 1000.0);
    }

    #[test]
    fn the_default_model_has_real_friction() {
        // Guards against someone "simplifying" the defaults to zero and making
        // every backtest look brilliant.
        let m = FillModel::default();
        assert!(m.half_spread_bps > 0.0);
        assert!(m.taker_fee_bps > 0.0);
        assert!(m.impact_coef > 0.0);
    }

    #[test]
    fn config_round_trips_through_json() {
        let m = FillModel::equities();
        let back: FillModel = serde_json::from_str(&serde_json::to_string(&m).unwrap()).unwrap();
        assert_eq!(back.half_spread_bps, m.half_spread_bps);
        assert_eq!(back.participation_cap, m.participation_cap);
    }

    #[test]
    fn partial_config_fills_in_defaults() {
        let m: FillModel = serde_json::from_str(r#"{"taker_fee_bps": 10.0}"#).unwrap();
        assert_eq!(m.taker_fee_bps, 10.0);
        assert_eq!(m.half_spread_bps, FillModel::default().half_spread_bps);
    }
}
