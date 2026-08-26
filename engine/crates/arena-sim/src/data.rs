//! Market data loading and the bar representation.
//!
//! The loader sniffs column names rather than assuming a fixed layout, because
//! the free data sources this project targets all disagree about them:
//! CryptoDataDownload emits a provenance line before its header and names its
//! volume column after the pair, Stooq uses plain title case, Yahoo exports
//! include an adjusted-close column. One sniffer beats one loader per vendor.

use anyhow::{anyhow, bail, Context, Result};
use arena_core::{Price, Qty, Ts};
use chrono::{NaiveDate, NaiveDateTime, TimeZone, Utc};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::path::Path;

/// One OHLCV bar. `ts` is the bar's *close* time in nanoseconds — using close
/// time consistently is what stops a backtest from accidentally acting on a bar
/// before it finished forming.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct Bar {
    pub ts: Ts,
    pub open: Price,
    pub high: Price,
    pub low: Price,
    pub close: Price,
    pub volume: Qty,
}

impl Bar {
    /// Typical price, the usual reference for a fill inside a bar.
    pub fn typical(&self) -> Price {
        Price((self.high.raw() + self.low.raw() + self.close.raw()) / 3)
    }

    /// True range against a previous close, the input to ATR.
    pub fn true_range(&self, prev_close: Option<Price>) -> Price {
        let hl = self.high - self.low;
        match prev_close {
            None => hl,
            Some(pc) => hl.max((self.high - pc).abs()).max((self.low - pc).abs()),
        }
    }

    /// A bar is internally consistent if the extremes bracket the endpoints.
    /// Vendor CSVs do occasionally violate this, and a bad bar silently
    /// distorts every fill in the interval.
    pub fn is_coherent(&self) -> bool {
        self.high >= self.low
            && self.high >= self.open
            && self.high >= self.close
            && self.low <= self.open
            && self.low <= self.close
            && !self.volume.is_negative()
    }
}

/// Bar interval, which determines the annualisation factor for metrics.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Interval {
    Minute,
    Hour,
    Day,
}

impl Interval {
    pub fn nanos(self) -> i64 {
        match self {
            Interval::Minute => 60_000_000_000,
            Interval::Hour => 3_600_000_000_000,
            Interval::Day => 86_400_000_000_000,
        }
    }

    /// Periods per year, used to annualise Sharpe and volatility. Crypto trades
    /// every day; equities do not, and using 365 for a stock overstates its
    /// Sharpe by about 20%.
    pub fn periods_per_year(self, trades_every_day: bool) -> f64 {
        let days = if trades_every_day { 365.0 } else { 252.0 };
        match self {
            Interval::Minute => days * 1440.0,
            Interval::Hour => days * 24.0,
            Interval::Day => days,
        }
    }

    pub fn parse(s: &str) -> Result<Self> {
        match s.to_ascii_lowercase().as_str() {
            "1m" | "minute" | "min" => Ok(Interval::Minute),
            "1h" | "hour" | "hourly" => Ok(Interval::Hour),
            "1d" | "day" | "daily" => Ok(Interval::Day),
            other => bail!("unsupported interval: {other}"),
        }
    }
}

/// A loaded price series for one symbol.
#[derive(Debug, Clone)]
pub struct Series {
    pub symbol: String,
    pub interval: Interval,
    pub bars: Vec<Bar>,
}

impl Series {
    /// Keep only bars within `[from, to]` (inclusive), in nanoseconds.
    pub fn slice_range(&self, from: Option<Ts>, to: Option<Ts>) -> Series {
        let bars = self
            .bars
            .iter()
            .filter(|b| from.is_none_or(|f| b.ts >= f) && to.is_none_or(|t| b.ts <= t))
            .copied()
            .collect();
        Series {
            symbol: self.symbol.clone(),
            interval: self.interval,
            bars,
        }
    }

    pub fn first_ts(&self) -> Option<Ts> {
        self.bars.first().map(|b| b.ts)
    }

    pub fn last_ts(&self) -> Option<Ts> {
        self.bars.last().map(|b| b.ts)
    }
}

/// Parse a date or datetime string in any of the shapes the free vendors emit.
fn parse_ts(raw: &str) -> Result<Ts> {
    let s = raw.trim().trim_matches('"');

    // A bare integer is a Unix timestamp; the unit depends on magnitude, which
    // CryptoDataDownload has changed between seconds and milliseconds over time.
    if let Ok(n) = s.parse::<i64>() {
        return Ok(match n.abs() {
            x if x > 100_000_000_000_000_000 => n,          // nanoseconds
            x if x > 100_000_000_000_000 => n * 1_000,      // microseconds
            x if x > 100_000_000_000 => n * 1_000_000,      // milliseconds
            _ => n * 1_000_000_000,                          // seconds
        });
    }

    for fmt in [
        "%Y-%m-%d %H:%M:%S",
        "%Y-%m-%d %H:%M",
        "%Y-%m-%dT%H:%M:%S",
        "%Y-%m-%dT%H:%M:%SZ",
        "%m/%d/%Y %H:%M",
        "%Y-%m-%d %I-%p",
    ] {
        if let Ok(dt) = NaiveDateTime::parse_from_str(s, fmt) {
            return Ok(Utc.from_utc_datetime(&dt).timestamp_nanos_opt().unwrap_or(0));
        }
    }
    for fmt in ["%Y-%m-%d", "%m/%d/%Y", "%m/%d/%y", "%Y%m%d"] {
        if let Ok(d) = NaiveDate::parse_from_str(s, fmt) {
            // Daily bars are stamped at the UTC close of that day.
            let dt = d
                .and_hms_opt(23, 59, 59)
                .ok_or_else(|| anyhow!("bad date {s}"))?;
            return Ok(Utc.from_utc_datetime(&dt).timestamp_nanos_opt().unwrap_or(0));
        }
    }
    bail!("unrecognised timestamp format: {s:?}")
}

/// Map a vendor's header row to the columns we need.
struct ColumnMap {
    ts: usize,
    open: usize,
    high: usize,
    low: usize,
    close: usize,
    volume: Option<usize>,
}

impl ColumnMap {
    fn sniff(headers: &[String]) -> Result<Self> {
        let norm: Vec<String> = headers
            .iter()
            .map(|h| h.trim().to_ascii_lowercase())
            .collect();

        let find = |names: &[&str]| -> Option<usize> {
            names
                .iter()
                .find_map(|n| norm.iter().position(|h| h == n))
        };
        let find_prefix = |prefix: &str| -> Option<usize> {
            norm.iter().position(|h| h.starts_with(prefix))
        };

        // Prefer an explicit datetime column over a Unix column when both are
        // present: CryptoDataDownload ships both and its `unix` column has
        // silently changed units across vintages.
        let ts = find(&["date", "datetime", "timestamp", "time"])
            .or_else(|| find(&["unix"]))
            .ok_or_else(|| anyhow!("no date/timestamp column in {headers:?}"))?;

        Ok(Self {
            ts,
            open: find(&["open"]).ok_or_else(|| anyhow!("no open column"))?,
            high: find(&["high"]).ok_or_else(|| anyhow!("no high column"))?,
            low: find(&["low"]).ok_or_else(|| anyhow!("no low column"))?,
            // Prefer unadjusted close: adjusted series retroactively rewrite
            // history, which is exactly the lookahead a backtest must not have.
            close: find(&["close", "close/last"])
                .or_else(|| find(&["adj close"]))
                .ok_or_else(|| anyhow!("no close column"))?,
            // Vendors name volume every way imaginable ("Volume BTC",
            // "Volume USDT", "volume_from"); a prefix match covers them all.
            volume: find(&["volume"]).or_else(|| find_prefix("volume")),
        })
    }
}

fn parse_num(s: &str) -> Result<f64> {
    let cleaned: String = s
        .trim()
        .trim_matches('"')
        .chars()
        .filter(|c| !matches!(c, ',' | '$' | ' '))
        .collect();
    if cleaned.is_empty() || cleaned == "-" || cleaned.eq_ignore_ascii_case("null") {
        return Ok(f64::NAN);
    }
    cleaned
        .parse::<f64>()
        .with_context(|| format!("not a number: {s:?}"))
}

/// Load an OHLCV CSV, tolerating vendor preamble lines and column naming.
pub fn load_csv(path: &Path, symbol: &str, interval: Interval) -> Result<Series> {
    let raw = std::fs::read_to_string(path)
        .with_context(|| format!("reading {}", path.display()))?;

    // CryptoDataDownload prefixes a provenance URL line before the real header.
    // Find the first line that actually looks like a header.
    let body = raw
        .lines()
        .position(|l| {
            let low = l.to_ascii_lowercase();
            low.contains("open") && low.contains("high") && low.contains("close")
        })
        .map(|idx| raw.lines().skip(idx).collect::<Vec<_>>().join("\n"))
        .ok_or_else(|| anyhow!("no OHLC header row found in {}", path.display()))?;

    let mut rdr = csv::ReaderBuilder::new()
        .flexible(true)
        .from_reader(body.as_bytes());
    let headers: Vec<String> = rdr
        .headers()?
        .iter()
        .map(|s| s.to_string())
        .collect();
    let cols = ColumnMap::sniff(&headers)
        .with_context(|| format!("sniffing columns of {}", path.display()))?;

    let mut bars = Vec::new();
    let mut skipped = 0usize;
    for rec in rdr.records() {
        let rec = rec?;
        let get = |i: usize| rec.get(i).unwrap_or("");
        let Ok(ts) = parse_ts(get(cols.ts)) else {
            skipped += 1;
            continue;
        };
        let (o, h, l, c) = (
            parse_num(get(cols.open))?,
            parse_num(get(cols.high))?,
            parse_num(get(cols.low))?,
            parse_num(get(cols.close))?,
        );
        if [o, h, l, c].iter().any(|v| v.is_nan() || *v <= 0.0) {
            skipped += 1;
            continue;
        }
        let v = cols
            .volume
            .map(|i| parse_num(get(i)).unwrap_or(0.0))
            .unwrap_or(0.0);

        let bar = Bar {
            ts,
            open: Price::from_f64(o),
            high: Price::from_f64(h),
            low: Price::from_f64(l),
            close: Price::from_f64(c),
            volume: Qty::from_f64(if v.is_nan() || v < 0.0 { 0.0 } else { v }),
        };
        if !bar.is_coherent() {
            skipped += 1;
            continue;
        }
        bars.push(bar);
    }

    if bars.is_empty() {
        bail!("no usable bars in {} ({skipped} rows skipped)", path.display());
    }

    // Vendors ship both ascending and descending files; the simulator requires
    // chronological order and de-duplicated timestamps.
    bars.sort_by_key(|b| b.ts);
    bars.dedup_by_key(|b| b.ts);

    if skipped > 0 {
        tracing::warn!(
            file = %path.display(),
            skipped,
            kept = bars.len(),
            "skipped malformed rows while loading bars"
        );
    }

    Ok(Series {
        symbol: symbol.to_string(),
        interval,
        bars,
    })
}

/// Every series in a backtest, keyed by symbol.
#[derive(Debug, Clone, Default)]
pub struct DataSet {
    pub series: HashMap<String, Series>,
}

impl DataSet {
    pub fn insert(&mut self, series: Series) {
        self.series.insert(series.symbol.clone(), series);
    }

    pub fn get(&self, symbol: &str) -> Option<&Series> {
        self.series.get(symbol)
    }

    /// The union of every bar timestamp across all series, ascending. This is
    /// the backtest's clock: instruments that did not print a bar at a given
    /// time simply keep their previous mark.
    pub fn timeline(&self) -> Vec<Ts> {
        let mut all: Vec<Ts> = self
            .series
            .values()
            .flat_map(|s| s.bars.iter().map(|b| b.ts))
            .collect();
        all.sort_unstable();
        all.dedup();
        all
    }

    pub fn is_empty(&self) -> bool {
        self.series.is_empty() || self.series.values().all(|s| s.bars.is_empty())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;

    fn write_tmp(name: &str, contents: &str) -> std::path::PathBuf {
        let dir = std::env::temp_dir().join("arena-sim-tests");
        std::fs::create_dir_all(&dir).unwrap();
        let p = dir.join(name);
        let mut f = std::fs::File::create(&p).unwrap();
        f.write_all(contents.as_bytes()).unwrap();
        p
    }

    #[test]
    fn parses_stooq_style_daily() {
        let p = write_tmp(
            "stooq.csv",
            "Date,Open,High,Low,Close,Volume\n\
             2024-01-02,100.0,102.0,99.0,101.0,1000\n\
             2024-01-03,101.0,103.0,100.5,102.5,1200\n",
        );
        let s = load_csv(&p, "AAPL", Interval::Day).unwrap();
        assert_eq!(s.bars.len(), 2);
        assert_eq!(s.bars[0].close, Price::from_f64(101.0));
        assert_eq!(s.bars[1].volume, Qty::from_f64(1200.0));
    }

    #[test]
    fn skips_cryptodatadownload_preamble_and_pair_named_volume() {
        let p = write_tmp(
            "cdd.csv",
            "https://www.CryptoDataDownload.com\n\
             Unix,Date,Symbol,Open,High,Low,Close,Volume BTC,Volume USDT,tradecount\n\
             1704153600,2024-01-02 00:00:00,BTCUSDT,42000,43000,41500,42500,100,4250000,50\n",
        );
        let s = load_csv(&p, "BTC-USD", Interval::Day).unwrap();
        assert_eq!(s.bars.len(), 1);
        assert_eq!(s.bars[0].close, Price::from_f64(42500.0));
        assert_eq!(s.bars[0].volume, Qty::from_f64(100.0), "picked the base-asset volume");
    }

    #[test]
    fn sorts_descending_files_into_chronological_order() {
        let p = write_tmp(
            "desc.csv",
            "Date,Open,High,Low,Close,Volume\n\
             2024-01-03,101,103,100,102,1\n\
             2024-01-02,100,102,99,101,1\n",
        );
        let s = load_csv(&p, "X", Interval::Day).unwrap();
        assert!(s.bars[0].ts < s.bars[1].ts);
        assert_eq!(s.bars[0].close, Price::from_f64(101.0));
    }

    #[test]
    fn drops_incoherent_and_unparseable_rows_instead_of_failing() {
        let p = write_tmp(
            "dirty.csv",
            "Date,Open,High,Low,Close,Volume\n\
             2024-01-02,100,102,99,101,1000\n\
             not-a-date,1,2,3,4,5\n\
             2024-01-03,100,50,99,101,1000\n\
             2024-01-04,100,102,99,101,1000\n",
        );
        let s = load_csv(&p, "X", Interval::Day).unwrap();
        assert_eq!(s.bars.len(), 2, "the bad date and the high<low bar are dropped");
    }

    #[test]
    fn deduplicates_repeated_timestamps() {
        let p = write_tmp(
            "dupe.csv",
            "Date,Open,High,Low,Close,Volume\n\
             2024-01-02,100,102,99,101,1000\n\
             2024-01-02,100,102,99,101,1000\n",
        );
        assert_eq!(load_csv(&p, "X", Interval::Day).unwrap().bars.len(), 1);
    }

    #[test]
    fn unix_timestamps_are_scaled_by_magnitude() {
        assert_eq!(parse_ts("1704153600").unwrap(), 1_704_153_600_000_000_000);
        assert_eq!(parse_ts("1704153600000").unwrap(), 1_704_153_600_000_000_000);
    }

    #[test]
    fn prefers_unadjusted_close_over_adjusted() {
        // An adjusted close rewrites history after splits and dividends, which
        // is exactly the lookahead a backtest must not be given.
        let p = write_tmp(
            "yahoo.csv",
            "Date,Open,High,Low,Close,Adj Close,Volume\n\
             2024-01-02,100,102,99,101,95.5,1000\n",
        );
        let s = load_csv(&p, "X", Interval::Day).unwrap();
        assert_eq!(s.bars[0].close, Price::from_f64(101.0));
    }

    #[test]
    fn timeline_merges_series_without_duplicates() {
        let mut ds = DataSet::default();
        let mk = |sym: &str, ts: Vec<i64>| Series {
            symbol: sym.into(),
            interval: Interval::Day,
            bars: ts
                .into_iter()
                .map(|t| Bar {
                    ts: t,
                    open: Price::ONE,
                    high: Price::ONE,
                    low: Price::ONE,
                    close: Price::ONE,
                    volume: Qty::ONE,
                })
                .collect(),
        };
        ds.insert(mk("A", vec![1, 2, 3]));
        ds.insert(mk("B", vec![2, 3, 4]));
        assert_eq!(ds.timeline(), vec![1, 2, 3, 4]);
    }

    #[test]
    fn equity_and_crypto_annualise_differently() {
        assert_eq!(Interval::Day.periods_per_year(true), 365.0);
        assert_eq!(Interval::Day.periods_per_year(false), 252.0);
    }

    #[test]
    fn true_range_spans_the_gap_from_the_previous_close() {
        let b = Bar {
            ts: 0,
            open: Price::from_f64(105.0),
            high: Price::from_f64(106.0),
            low: Price::from_f64(104.0),
            close: Price::from_f64(105.0),
            volume: Qty::ONE,
        };
        assert_eq!(b.true_range(None), Price::from_f64(2.0));
        // Gapped up from 100: the true range covers the gap, not just the bar.
        assert_eq!(b.true_range(Some(Price::from_f64(100.0))), Price::from_f64(6.0));
    }
}
