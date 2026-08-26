//! The normalized instrument model.
//!
//! One representation covers crypto, equities, event contracts and futures. The
//! simulator and the matching engine never branch on asset class; they branch on
//! the *properties* declared here (settlement style, tick size, calendar). That
//! is what lets Phase 5 add a new asset class without touching the engine.

use crate::fixed::{Price, Qty};
use serde::{Deserialize, Serialize};

/// Interned instrument identifier. Symbols are strings at the API boundary and
/// small integers inside the hot loop.
pub type InstrumentId = u32;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AssetClass {
    Crypto,
    Equity,
    /// Binary outcome contracts (Kalshi). Price is a probability in [0, 1].
    Event,
    Future,
}

/// How a position converts to cash. This is the single property that lets the
/// metrics module handle a BTC position and a Kalshi contract with the same code.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Settlement {
    /// Marked to market continuously at the prevailing price.
    Continuous,
    /// Resolves to exactly 0 or 1 at expiry; marked at the current probability
    /// until then.
    Binary,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Instrument {
    pub id: InstrumentId,
    pub symbol: String,
    pub venue: String,
    pub class: AssetClass,
    pub settlement: Settlement,
    /// Minimum price increment. Orders are rounded to this before they enter the book.
    pub tick_size: Price,
    /// Minimum quantity increment.
    pub lot_size: Qty,
    pub quote_currency: String,
    /// Units of the underlying per contract. 1 for crypto/equity, 100 for an
    /// option, 1000 for some futures.
    pub contract_multiplier: Qty,
    /// Trading calendar key resolved by the Go platform layer. `None` means
    /// 24/7 (crypto).
    pub calendar_id: Option<String>,
    /// Expiry in nanoseconds since epoch, for event contracts and futures.
    pub expiry: Option<i64>,
    /// Whether the venue permits short positions in our paper model.
    #[serde(default = "default_true")]
    pub shortable: bool,
}

fn default_true() -> bool {
    true
}

impl Instrument {
    /// A 24/7 crypto spot pair.
    pub fn crypto(id: InstrumentId, symbol: &str, venue: &str, tick: f64, lot: f64) -> Self {
        Self {
            id,
            symbol: symbol.to_string(),
            venue: venue.to_string(),
            class: AssetClass::Crypto,
            settlement: Settlement::Continuous,
            tick_size: Price::from_f64(tick),
            lot_size: Qty::from_f64(lot),
            quote_currency: "USD".into(),
            contract_multiplier: Qty::ONE,
            calendar_id: None,
            expiry: None,
            shortable: true,
        }
    }

    /// A US cash equity, gated by the XNYS session calendar.
    pub fn equity(id: InstrumentId, symbol: &str) -> Self {
        Self {
            id,
            symbol: symbol.to_string(),
            venue: "XNAS".into(),
            class: AssetClass::Equity,
            settlement: Settlement::Continuous,
            tick_size: Price::from_f64(0.01),
            lot_size: Qty::from_f64(1.0),
            quote_currency: "USD".into(),
            contract_multiplier: Qty::ONE,
            calendar_id: Some("XNYS".into()),
            expiry: None,
            shortable: true,
        }
    }

    /// A Kalshi binary event contract. Prices are probabilities quoted in cents,
    /// normalized here to [0, 1] with a 1-cent tick.
    pub fn event(id: InstrumentId, ticker: &str, expiry_ns: i64) -> Self {
        Self {
            id,
            symbol: ticker.to_string(),
            venue: "KALSHI".into(),
            class: AssetClass::Event,
            settlement: Settlement::Binary,
            tick_size: Price::from_f64(0.01),
            lot_size: Qty::from_f64(1.0),
            quote_currency: "USD".into(),
            contract_multiplier: Qty::ONE,
            calendar_id: None,
            expiry: Some(expiry_ns),
            // You cannot short a Kalshi YES contract; you buy the NO side
            // instead, which the platform layer models as a separate instrument.
            shortable: false,
        }
    }

    /// Clamp and round a price to something this instrument can actually quote.
    /// Binary instruments are additionally clamped to [0, 1] — an agent that
    /// asks to buy a probability at 1.40 is hallucinating, and the engine should
    /// not encode that mistake into a position.
    pub fn normalize_price(&self, price: Price) -> Price {
        let rounded = price.round_to(self.tick_size);
        match self.settlement {
            Settlement::Binary => rounded.max(Price::ZERO).min(Price::ONE),
            Settlement::Continuous => rounded.max(Price::ZERO),
        }
    }

    /// Round a quantity down to a tradable lot. Rounding *down* matters: an
    /// agent that asks for 0.7 lots gets 0, never 1, so risk limits expressed in
    /// units are never exceeded by rounding.
    pub fn normalize_qty(&self, qty: Qty) -> Qty {
        let sign = if qty.is_negative() { -1 } else { 1 };
        Qty(sign * qty.abs().round_down_to(self.lot_size).raw())
    }

    pub fn is_binary(&self) -> bool {
        matches!(self.settlement, Settlement::Binary)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn binary_prices_are_clamped_to_probability_range() {
        let inst = Instrument::event(1, "TEST-24", 0);
        assert_eq!(inst.normalize_price(Price::from_f64(1.40)), Price::ONE);
        assert_eq!(inst.normalize_price(Price::from_f64(-0.2)), Price::ZERO);
        assert_eq!(inst.normalize_price(Price::from_f64(0.6234)), Price::from_f64(0.62));
    }

    #[test]
    fn equity_qty_rounds_down_to_whole_shares() {
        let inst = Instrument::equity(1, "AAPL");
        assert_eq!(inst.normalize_qty(Qty::from_f64(10.9)), Qty::from_f64(10.0));
        assert_eq!(inst.normalize_qty(Qty::from_f64(0.7)), Qty::ZERO);
    }

    #[test]
    fn negative_qty_rounds_toward_zero_not_away() {
        let inst = Instrument::equity(1, "AAPL");
        // -10.9 shares must become -10, not -11: rounding must never *increase*
        // the absolute size of a position.
        assert_eq!(inst.normalize_qty(Qty::from_f64(-10.9)), Qty::from_f64(-10.0));
    }

    #[test]
    fn crypto_keeps_fractional_size() {
        let inst = Instrument::crypto(1, "BTC-USD", "COINBASE", 0.01, 0.00000001);
        assert_eq!(inst.normalize_qty(Qty::from_f64(0.0125)), Qty::from_f64(0.0125));
    }
}
