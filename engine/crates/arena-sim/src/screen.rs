//! One cheap row per symbol, so an agent can look at a whole universe.
//!
//! A decision used to carry three hundred bars for every instrument. That is
//! fine for the handful of symbols somebody picked by hand and impossible for a
//! universe: five hundred symbols would be about thirteen megabytes per
//! decision and three gigabytes over a backtest, serialised and parsed on every
//! tick.
//!
//! So the shape changes. Every symbol gets a screening row — a dozen numbers,
//! roughly two hundred bytes — and deep history is reserved for the few the
//! agent is actually holding or has just asked about. Screening the universe
//! and then looking closer at a shortlist is what a person does, and it is the
//! only shape that stays flat as the universe grows.

use serde::{Deserialize, Serialize};

use crate::indicators::{atr, momentum, realized_vol, rsi};

/// What an agent sees for every symbol in its universe, every bar.
///
/// Every field is derived from bars we already have. There is no sector,
/// industry or fundamental data anywhere in this platform, so a screen built on
/// them would be a promise nothing could keep.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ScreenRow {
    pub symbol: String,
    pub last: f64,
    /// Whether it can be traded right now. A closed market is still worth
    /// ranking — an agent may want to queue an intent for the open.
    pub is_open: bool,

    /// Fractional return over the last 1, 5, 20 and 60 bars. Four horizons
    /// because "going up" means different things over a week and a quarter,
    /// and an agent that can only see one of them cannot tell a trend from a
    /// bounce.
    pub ret_1: Option<f64>,
    pub ret_5: Option<f64>,
    pub ret_20: Option<f64>,
    pub ret_60: Option<f64>,

    /// Annualised realised volatility. The denominator of most position sizing.
    pub realized_vol: Option<f64>,
    pub rsi: Option<f64>,
    pub atr: Option<f64>,

    /// Where the last close sits in the 52-week range, 0 at the low and 1 at
    /// the high. Scale-free, so it compares across a $4 stock and a $400 one.
    pub range_pos: Option<f64>,
    /// Recent volume against its own average. Above one is unusual activity,
    /// which is often what makes a name worth looking at at all.
    pub volume_ratio: Option<f64>,

    /// Correlation of this symbol's returns to the universe's average return.
    ///
    /// The field that makes diversification expressible. Without it an agent
    /// ranking on momentum alone reliably picks five names that are the same
    /// bet, and discovers the concentration only in the drawdown.
    pub corr_to_universe: Option<f64>,
}

/// The window each screening statistic is measured over.
#[derive(Debug, Clone, Copy)]
pub struct ScreenConfig {
    pub vol_window: usize,
    pub rsi_window: usize,
    pub atr_window: usize,
    pub range_window: usize,
    pub volume_window: usize,
    pub corr_window: usize,
    pub periods_per_year: f64,
}

impl Default for ScreenConfig {
    fn default() -> Self {
        Self {
            vol_window: 20,
            rsi_window: 14,
            atr_window: 14,
            // A year of daily bars: the conventional 52-week range.
            range_window: 252,
            volume_window: 20,
            corr_window: 60,
            periods_per_year: 252.0,
        }
    }
}

/// Bars for one symbol, as the screen needs them.
pub struct SymbolBars<'a> {
    pub symbol: &'a str,
    pub is_open: bool,
    pub closes: &'a [f64],
    pub highs: &'a [f64],
    pub lows: &'a [f64],
    pub volumes: &'a [f64],
}

/// Build a screening row for every symbol.
///
/// Correlation is computed here rather than per symbol because it is the one
/// statistic that is about the universe rather than the name: it needs the
/// average return across everything, which no single symbol can see.
pub fn build(symbols: &[SymbolBars<'_>], cfg: &ScreenConfig) -> Vec<ScreenRow> {
    let market = market_returns(symbols, cfg.corr_window);

    symbols
        .iter()
        .map(|s| {
            let last = s.closes.last().copied().unwrap_or(0.0);
            ScreenRow {
                symbol: s.symbol.to_string(),
                last,
                is_open: s.is_open,
                ret_1: momentum(s.closes, 1),
                ret_5: momentum(s.closes, 5),
                ret_20: momentum(s.closes, 20),
                ret_60: momentum(s.closes, 60),
                realized_vol: realized_vol(s.closes, cfg.vol_window, cfg.periods_per_year),
                rsi: rsi(s.closes, cfg.rsi_window),
                atr: atr(s.highs, s.lows, s.closes, cfg.atr_window),
                range_pos: range_position(s.closes, cfg.range_window),
                volume_ratio: volume_ratio(s.volumes, cfg.volume_window),
                corr_to_universe: market
                    .as_ref()
                    .and_then(|m| correlation(&returns(s.closes, cfg.corr_window), m)),
            }
        })
        .collect()
}

/// Where the last close sits between the window's low and high.
///
/// None when the range has no width — a symbol that has not moved has no
/// meaningful position within its own range, and reporting 0.5 would look like
/// a measurement rather than an absence.
fn range_position(closes: &[f64], window: usize) -> Option<f64> {
    if closes.is_empty() {
        return None;
    }
    let start = closes.len().saturating_sub(window);
    let slice = &closes[start..];
    let (mut low, mut high) = (f64::INFINITY, f64::NEG_INFINITY);
    for &c in slice {
        low = low.min(c);
        high = high.max(c);
    }
    if !low.is_finite() || !high.is_finite() || high - low <= f64::EPSILON {
        return None;
    }
    Some(((slice[slice.len() - 1] - low) / (high - low)).clamp(0.0, 1.0))
}

/// The last bar's volume against the average of the window before it.
fn volume_ratio(volumes: &[f64], window: usize) -> Option<f64> {
    if volumes.len() < 2 {
        return None;
    }
    let last = *volumes.last()?;
    let start = volumes.len().saturating_sub(window + 1);
    let prior = &volumes[start..volumes.len() - 1];
    if prior.is_empty() {
        return None;
    }
    let mean = prior.iter().sum::<f64>() / prior.len() as f64;
    if mean <= 0.0 {
        return None;
    }
    Some(last / mean)
}

/// Simple returns over the last `window` bars, oldest first.
fn returns(closes: &[f64], window: usize) -> Vec<f64> {
    if closes.len() < 2 {
        return Vec::new();
    }
    let start = closes.len().saturating_sub(window + 1);
    closes[start..]
        .windows(2)
        .filter_map(|w| {
            if w[0] > 0.0 {
                Some((w[1] - w[0]) / w[0])
            } else {
                None
            }
        })
        .collect()
}

/// The universe's average return per bar — the series everything is correlated
/// against. Equal-weighted, because a cap weighting would need market caps this
/// platform does not have.
fn market_returns(symbols: &[SymbolBars<'_>], window: usize) -> Option<Vec<f64>> {
    let series: Vec<Vec<f64>> = symbols.iter().map(|s| returns(s.closes, window)).collect();
    let shortest = series.iter().map(Vec::len).min()?;
    if shortest < 2 {
        return None;
    }

    let mut out = vec![0.0; shortest];
    for r in &series {
        // Align at the end: the most recent bars are the ones that overlap.
        let offset = r.len() - shortest;
        for (i, slot) in out.iter_mut().enumerate() {
            *slot += r[offset + i];
        }
    }
    let n = series.len() as f64;
    for slot in &mut out {
        *slot /= n;
    }
    Some(out)
}

/// Pearson correlation over the overlapping tail of two series.
fn correlation(a: &[f64], b: &[f64]) -> Option<f64> {
    let n = a.len().min(b.len());
    if n < 2 {
        return None;
    }
    let (a, b) = (&a[a.len() - n..], &b[b.len() - n..]);

    let mean_a = a.iter().sum::<f64>() / n as f64;
    let mean_b = b.iter().sum::<f64>() / n as f64;

    let (mut cov, mut var_a, mut var_b) = (0.0, 0.0, 0.0);
    for i in 0..n {
        let (da, db) = (a[i] - mean_a, b[i] - mean_b);
        cov += da * db;
        var_a += da * da;
        var_b += db * db;
    }
    if var_a <= 0.0 || var_b <= 0.0 {
        // A series that never moved has no correlation with anything. Zero
        // would claim independence, which is a different and stronger thing.
        return None;
    }
    Some((cov / (var_a.sqrt() * var_b.sqrt())).clamp(-1.0, 1.0))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn bars<'a>(symbol: &'a str, closes: &'a [f64]) -> SymbolBars<'a> {
        SymbolBars {
            symbol,
            is_open: true,
            closes,
            highs: closes,
            lows: closes,
            volumes: closes,
        }
    }

    /// Two symbols moving in lockstep are the same bet. An agent that ranks on
    /// momentum alone will pick both and discover the concentration in the
    /// drawdown; this is the number that lets it notice first.
    #[test]
    fn identical_movers_are_perfectly_correlated() {
        let a: Vec<f64> = (0..80).map(|i| 100.0 + i as f64).collect();
        let b: Vec<f64> = (0..80).map(|i| 50.0 + i as f64 * 0.5).collect();
        let rows = build(&[bars("A", &a), bars("B", &b)], &ScreenConfig::default());

        for row in &rows {
            let c = row.corr_to_universe.expect("correlation");
            assert!(c > 0.99, "{} correlated {c} with a universe it defines", row.symbol);
        }
    }

    /// Build a price path from a sequence of returns.
    ///
    /// Correlation is between *returns*, not prices, and the difference is easy
    /// to get wrong: a straight line up and a straight line down both have
    /// monotonically shrinking returns, so their return series are strongly
    /// *positively* correlated. Testing the property needs paths whose returns
    /// genuinely oppose each other.
    fn path(returns: &[f64]) -> Vec<f64> {
        let mut price = 100.0;
        let mut out = vec![price];
        for r in returns {
            price *= 1.0 + r;
            out.push(price);
        }
        out
    }

    /// A symbol moving against everything else is the diversifier, and must not
    /// be reported as merely uncorrelated.
    #[test]
    fn an_inverse_mover_is_negatively_correlated() {
        let wiggle: Vec<f64> = (0..80)
            .map(|i| if i % 2 == 0 { 0.01 } else { -0.009 })
            .collect();
        let mirror: Vec<f64> = wiggle.iter().map(|r| -r).collect();

        let a = path(&wiggle);
        let b = path(&wiggle);
        let against = path(&mirror);

        let rows = build(
            &[bars("A", &a), bars("B", &b), bars("AGAINST", &against)],
            &ScreenConfig::default(),
        );
        let d = rows.iter().find(|r| r.symbol == "AGAINST").unwrap();
        assert!(
            d.corr_to_universe.unwrap() < -0.5,
            "an inverse mover reported {:?}",
            d.corr_to_universe
        );

        // And the two that move together are on the other side of zero.
        let a_row = rows.iter().find(|r| r.symbol == "A").unwrap();
        assert!(a_row.corr_to_universe.unwrap() > 0.5);
    }

    /// A flat series has no correlation with anything. Zero would claim
    /// independence, which is a stronger and different statement than "unknown".
    #[test]
    fn a_flat_series_has_no_correlation() {
        let flat = vec![100.0; 80];
        let moving: Vec<f64> = (0..80).map(|i| 100.0 + i as f64).collect();
        let rows = build(&[bars("FLAT", &flat), bars("UP", &moving)], &ScreenConfig::default());

        let f = rows.iter().find(|r| r.symbol == "FLAT").unwrap();
        assert!(f.corr_to_universe.is_none(), "flat reported {:?}", f.corr_to_universe);
    }

    #[test]
    fn range_position_spans_low_to_high() {
        let mut closes: Vec<f64> = (0..100).map(|i| 100.0 + i as f64).collect();
        assert_eq!(range_position(&closes, 252), Some(1.0), "a new high is the top");

        closes.push(100.0);
        assert_eq!(range_position(&closes, 252), Some(0.0), "a new low is the bottom");

        closes.push(150.0);
        let mid = range_position(&closes, 252).unwrap();
        assert!((mid - 0.5124).abs() < 0.01, "mid-range reported {mid}");
    }

    #[test]
    fn a_range_with_no_width_is_unknown() {
        assert_eq!(range_position(&[100.0; 50], 252), None);
        assert_eq!(range_position(&[], 252), None);
    }

    #[test]
    fn volume_ratio_compares_to_its_own_average() {
        let mut v = vec![100.0; 20];
        v.push(300.0);
        let r = volume_ratio(&v, 20).unwrap();
        assert!((r - 3.0).abs() < 1e-9, "a tripling reported {r}");

        let steady = vec![100.0; 21];
        assert!((volume_ratio(&steady, 20).unwrap() - 1.0).abs() < 1e-9);
    }

    /// Every field is optional for a reason: a symbol listed last week has no
    /// 60-bar return, and inventing one would be a number an agent trades on.
    #[test]
    fn a_short_history_reports_absence_not_zero() {
        let short = vec![100.0, 101.0, 102.0];
        let rows = build(&[bars("NEW", &short)], &ScreenConfig::default());
        let r = &rows[0];

        assert!(r.ret_1.is_some(), "a one-bar return needs two bars");
        assert!(r.ret_20.is_none(), "reported a 20-bar return from 3 bars");
        assert!(r.ret_60.is_none(), "reported a 60-bar return from 3 bars");
        assert!(r.rsi.is_none());
        assert_eq!(r.last, 102.0);
    }

    /// The row is what makes a universe affordable, so its size is a property
    /// worth pinning rather than assuming.
    #[test]
    fn a_row_stays_small() {
        let closes: Vec<f64> = (0..300).map(|i| 100.0 + (i as f64 * 0.37).sin()).collect();
        let rows = build(&[bars("AAPL", &closes)], &ScreenConfig::default());
        let bytes = serde_json::to_string(&rows[0]).unwrap().len();

        assert!(bytes < 400, "a screening row serialised to {bytes} bytes");
    }

    #[test]
    fn an_empty_universe_is_not_a_panic() {
        assert!(build(&[], &ScreenConfig::default()).is_empty());
    }
}
