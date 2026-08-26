//! Technical indicators, computed engine-side.
//!
//! These are what the `get_technicals` agent tool returns. Computing them here
//! rather than in each agent means every agent sees the same numbers computed
//! the same way — otherwise a "momentum" agent and a "contrarian" agent could
//! disagree about the price history itself, and their comparison would be
//! meaningless.
//!
//! Everything takes a plain close-price slice and returns `Option`, `None`
//! meaning "not enough history yet". Returning `None` rather than a partial
//! value matters: an RSI computed from 3 of its 14 required bars is not a
//! rough RSI, it is a different and misleading number.

use serde::{Deserialize, Serialize};

/// A snapshot of every indicator at one point in time.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Technicals {
    pub last: f64,
    pub sma_fast: Option<f64>,
    pub sma_slow: Option<f64>,
    pub ema_fast: Option<f64>,
    pub ema_slow: Option<f64>,
    pub rsi: Option<f64>,
    pub atr: Option<f64>,
    /// Standard deviations of the last close from its rolling mean. The
    /// contrarian agent's core signal.
    pub zscore: Option<f64>,
    /// Annualised realised volatility from log returns.
    pub realized_vol: Option<f64>,
    /// Fractional price change over the momentum window. The momentum agent's
    /// core signal.
    pub momentum: Option<f64>,
    pub bollinger_upper: Option<f64>,
    pub bollinger_lower: Option<f64>,
    /// Fast SMA minus slow SMA, normalised by price — a scale-free trend read.
    pub trend_strength: Option<f64>,
}

pub fn sma(values: &[f64], window: usize) -> Option<f64> {
    if window == 0 || values.len() < window {
        return None;
    }
    Some(values[values.len() - window..].iter().sum::<f64>() / window as f64)
}

/// Exponential moving average, seeded with the SMA of the first `window`
/// values so the series does not spend its first N bars converging away from
/// an arbitrary starting point.
pub fn ema(values: &[f64], window: usize) -> Option<f64> {
    if window == 0 || values.len() < window {
        return None;
    }
    let alpha = 2.0 / (window as f64 + 1.0);
    let mut e = values[..window].iter().sum::<f64>() / window as f64;
    for v in &values[window..] {
        e = alpha * v + (1.0 - alpha) * e;
    }
    Some(e)
}

pub fn stddev(values: &[f64], window: usize) -> Option<f64> {
    if window < 2 || values.len() < window {
        return None;
    }
    let slice = &values[values.len() - window..];
    let mean = slice.iter().sum::<f64>() / window as f64;
    let var = slice.iter().map(|v| (v - mean).powi(2)).sum::<f64>() / (window - 1) as f64;
    Some(var.sqrt())
}

/// Wilder's RSI. Uses Wilder smoothing (not a simple average of gains), which
/// is what every charting package means by "RSI(14)".
pub fn rsi(values: &[f64], window: usize) -> Option<f64> {
    if window == 0 || values.len() < window + 1 {
        return None;
    }
    let deltas: Vec<f64> = values.windows(2).map(|w| w[1] - w[0]).collect();

    let mut avg_gain = deltas[..window].iter().map(|d| d.max(0.0)).sum::<f64>() / window as f64;
    let mut avg_loss = deltas[..window].iter().map(|d| (-d).max(0.0)).sum::<f64>() / window as f64;

    for d in &deltas[window..] {
        avg_gain = (avg_gain * (window as f64 - 1.0) + d.max(0.0)) / window as f64;
        avg_loss = (avg_loss * (window as f64 - 1.0) + (-d).max(0.0)) / window as f64;
    }

    // No losses at all means a maximally overbought reading, not a divide by zero.
    if avg_loss == 0.0 {
        return Some(if avg_gain > 0.0 { 100.0 } else { 50.0 });
    }
    Some(100.0 - 100.0 / (1.0 + avg_gain / avg_loss))
}

/// Average true range over `highs`/`lows`/`closes`, Wilder-smoothed.
pub fn atr(highs: &[f64], lows: &[f64], closes: &[f64], window: usize) -> Option<f64> {
    let n = closes.len();
    if window == 0 || n < window + 1 || highs.len() != n || lows.len() != n {
        return None;
    }
    let mut trs = Vec::with_capacity(n - 1);
    for i in 1..n {
        let hl = highs[i] - lows[i];
        let hc = (highs[i] - closes[i - 1]).abs();
        let lc = (lows[i] - closes[i - 1]).abs();
        trs.push(hl.max(hc).max(lc));
    }
    let mut a = trs[..window].iter().sum::<f64>() / window as f64;
    for tr in &trs[window..] {
        a = (a * (window as f64 - 1.0) + tr) / window as f64;
    }
    Some(a)
}

/// How many standard deviations the latest value sits from its rolling mean.
pub fn zscore(values: &[f64], window: usize) -> Option<f64> {
    let mean = sma(values, window)?;
    let sd = stddev(values, window)?;
    if sd == 0.0 {
        // A perfectly flat window has no deviation to measure. Zero is the
        // honest answer: the latest value is exactly at the mean.
        return Some(0.0);
    }
    Some((values[values.len() - 1] - mean) / sd)
}

/// Annualised volatility of log returns over `window` observations.
pub fn realized_vol(values: &[f64], window: usize, periods_per_year: f64) -> Option<f64> {
    if window < 2 || values.len() < window + 1 {
        return None;
    }
    let slice = &values[values.len() - window - 1..];
    let rets: Vec<f64> = slice
        .windows(2)
        .filter(|w| w[0] > 0.0 && w[1] > 0.0)
        .map(|w| (w[1] / w[0]).ln())
        .collect();
    if rets.len() < 2 {
        return None;
    }
    let mean = rets.iter().sum::<f64>() / rets.len() as f64;
    let var = rets.iter().map(|r| (r - mean).powi(2)).sum::<f64>() / (rets.len() - 1) as f64;
    Some(var.sqrt() * periods_per_year.sqrt())
}

/// Fractional price change over `window` bars.
pub fn momentum(values: &[f64], window: usize) -> Option<f64> {
    if window == 0 || values.len() < window + 1 {
        return None;
    }
    let past = values[values.len() - 1 - window];
    if past == 0.0 {
        return None;
    }
    Some(values[values.len() - 1] / past - 1.0)
}

/// Window sizes for a technicals snapshot. Defaults are the conventional ones
/// so the numbers match what a human would see on a chart.
#[derive(Debug, Clone, Copy, Serialize, Deserialize)]
pub struct IndicatorConfig {
    pub fast: usize,
    pub slow: usize,
    pub rsi_window: usize,
    pub atr_window: usize,
    pub zscore_window: usize,
    pub vol_window: usize,
    pub momentum_window: usize,
    pub bollinger_k: f64,
    pub periods_per_year: f64,
}

impl Default for IndicatorConfig {
    fn default() -> Self {
        Self {
            fast: 10,
            slow: 30,
            rsi_window: 14,
            atr_window: 14,
            zscore_window: 20,
            vol_window: 20,
            momentum_window: 10,
            bollinger_k: 2.0,
            periods_per_year: 365.0,
        }
    }
}

/// Compute every indicator from a bar history.
pub fn compute(
    highs: &[f64],
    lows: &[f64],
    closes: &[f64],
    cfg: &IndicatorConfig,
) -> Technicals {
    let boll_mid = sma(closes, cfg.zscore_window);
    let boll_sd = stddev(closes, cfg.zscore_window);
    Technicals {
        last: closes.last().copied().unwrap_or(0.0),
        sma_fast: sma(closes, cfg.fast),
        sma_slow: sma(closes, cfg.slow),
        ema_fast: ema(closes, cfg.fast),
        ema_slow: ema(closes, cfg.slow),
        rsi: rsi(closes, cfg.rsi_window),
        atr: atr(highs, lows, closes, cfg.atr_window),
        zscore: zscore(closes, cfg.zscore_window),
        realized_vol: realized_vol(closes, cfg.vol_window, cfg.periods_per_year),
        momentum: momentum(closes, cfg.momentum_window),
        bollinger_upper: match (boll_mid, boll_sd) {
            (Some(m), Some(s)) => Some(m + cfg.bollinger_k * s),
            _ => None,
        },
        bollinger_lower: match (boll_mid, boll_sd) {
            (Some(m), Some(s)) => Some(m - cfg.bollinger_k * s),
            _ => None,
        },
        trend_strength: match (sma(closes, cfg.fast), sma(closes, cfg.slow)) {
            (Some(f), Some(s)) if s != 0.0 => Some((f - s) / s),
            _ => None,
        },
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use approx::assert_relative_eq;

    #[test]
    fn indicators_return_none_before_enough_history() {
        let v = [1.0, 2.0, 3.0];
        assert!(sma(&v, 5).is_none());
        assert!(rsi(&v, 14).is_none());
        assert!(zscore(&v, 20).is_none());
        assert!(momentum(&v, 10).is_none());
    }

    #[test]
    fn sma_is_the_arithmetic_mean_of_the_window() {
        let v = [1.0, 2.0, 3.0, 4.0, 100.0];
        assert_relative_eq!(sma(&v, 3).unwrap(), (3.0 + 4.0 + 100.0) / 3.0);
    }

    #[test]
    fn ema_weights_recent_values_more_than_sma() {
        let mut v: Vec<f64> = (0..30).map(|_| 100.0).collect();
        v.push(200.0);
        let e = ema(&v, 10).unwrap();
        let s = sma(&v, 10).unwrap();
        assert!(e > s, "EMA {e} should react faster than SMA {s}");
    }

    #[test]
    fn rsi_of_a_monotonic_rise_is_one_hundred() {
        let v: Vec<f64> = (1..=30).map(|i| i as f64).collect();
        assert_relative_eq!(rsi(&v, 14).unwrap(), 100.0);
    }

    #[test]
    fn rsi_of_a_monotonic_fall_is_zero() {
        let v: Vec<f64> = (1..=30).rev().map(|i| i as f64).collect();
        assert_relative_eq!(rsi(&v, 14).unwrap(), 0.0, epsilon = 1e-9);
    }

    #[test]
    fn rsi_of_a_flat_series_is_neutral_not_a_division_by_zero() {
        let v = vec![100.0; 30];
        assert_relative_eq!(rsi(&v, 14).unwrap(), 50.0);
    }

    #[test]
    fn rsi_sits_in_range_for_noisy_input() {
        let v: Vec<f64> = (0..100)
            .map(|i| 100.0 + (i as f64 * 0.7).sin() * 5.0)
            .collect();
        let r = rsi(&v, 14).unwrap();
        assert!((0.0..=100.0).contains(&r), "rsi {r} out of range");
    }

    #[test]
    fn zscore_is_zero_at_the_mean_and_signed_away_from_it() {
        let mut v = vec![100.0; 19];
        v.push(100.0);
        assert_relative_eq!(zscore(&v, 20).unwrap(), 0.0);

        let mut up = vec![100.0; 19];
        up.push(130.0);
        assert!(zscore(&up, 20).unwrap() > 0.0);

        let mut down = vec![100.0; 19];
        down.push(70.0);
        assert!(zscore(&down, 20).unwrap() < 0.0);
    }

    #[test]
    fn momentum_measures_fractional_change_over_the_window() {
        let v: Vec<f64> = vec![100.0, 101.0, 102.0, 103.0, 104.0, 110.0];
        // 110 vs the value 5 bars back (100) is +10%.
        assert_relative_eq!(momentum(&v, 5).unwrap(), 0.10, epsilon = 1e-12);
    }

    #[test]
    fn atr_spans_gaps_not_just_intraday_range() {
        let highs: Vec<f64> = (0..20).map(|i| 100.0 + i as f64 * 10.0 + 1.0).collect();
        let lows: Vec<f64> = (0..20).map(|i| 100.0 + i as f64 * 10.0 - 1.0).collect();
        let closes: Vec<f64> = (0..20).map(|i| 100.0 + i as f64 * 10.0).collect();
        let a = atr(&highs, &lows, &closes, 14).unwrap();
        // The bars are only 2 wide but gap 10 each time; ATR must see the gap.
        assert!(a > 2.0, "atr {a} ignored the overnight gaps");
    }

    #[test]
    fn realized_vol_grows_with_dispersion() {
        let calm: Vec<f64> = (0..50).map(|i| 100.0 + (i % 2) as f64 * 0.1).collect();
        let wild: Vec<f64> = (0..50).map(|i| 100.0 + (i % 2) as f64 * 10.0).collect();
        assert!(
            realized_vol(&wild, 20, 365.0).unwrap() > realized_vol(&calm, 20, 365.0).unwrap()
        );
    }

    #[test]
    fn bollinger_bands_bracket_the_mean() {
        let v: Vec<f64> = (0..40).map(|i| 100.0 + (i as f64 * 0.5).sin()).collect();
        let t = compute(&v, &v, &v, &IndicatorConfig::default());
        let (u, l) = (t.bollinger_upper.unwrap(), t.bollinger_lower.unwrap());
        assert!(u > l);
        let mid = sma(&v, 20).unwrap();
        assert_relative_eq!((u + l) / 2.0, mid, epsilon = 1e-9);
    }

    #[test]
    fn compute_fills_what_it_can_and_leaves_the_rest_none() {
        // 12 bars: enough for SMA(10) but not SMA(30) or RSI(14).
        let v: Vec<f64> = (0..12).map(|i| 100.0 + i as f64).collect();
        let t = compute(&v, &v, &v, &IndicatorConfig::default());
        assert!(t.sma_fast.is_some());
        assert!(t.sma_slow.is_none());
        assert!(t.rsi.is_none());
        assert_eq!(t.last, 111.0);
    }
}
