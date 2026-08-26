//! Position and cash accounting.
//!
//! Realized P&L uses average-cost basis. The subtle case is a position that
//! flips sign in a single fill (long 5, sell 8): the first 5 units realize
//! against the old basis, the remaining 3 open a new short at the fill price.
//! Getting that wrong silently corrupts every downstream metric, so it is tested
//! directly.

use crate::fixed::{Notional, Price, Qty};
use crate::instrument::{InstrumentId, Settlement};
use crate::order::Side;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct Position {
    pub instrument: InstrumentId,
    /// Signed: positive is long, negative is short.
    pub qty: Qty,
    /// Average cost of the open position. Meaningless when `qty` is zero.
    pub avg_price: Price,
    pub realized_pnl: Notional,
    /// Lifetime traded volume in units, used for turnover metrics.
    pub volume: Qty,
    pub fees_paid: Notional,
}

impl Position {
    pub fn new(instrument: InstrumentId) -> Self {
        Self {
            instrument,
            ..Default::default()
        }
    }

    pub fn is_flat(&self) -> bool {
        self.qty.is_zero()
    }

    pub fn is_long(&self) -> bool {
        self.qty.is_positive()
    }

    /// Mark-to-market P&L of the open position at `mark`.
    pub fn unrealized_pnl(&self, mark: Price) -> Notional {
        if self.qty.is_zero() {
            return Notional::ZERO;
        }
        (mark - self.avg_price).notional(self.qty)
    }

    /// Signed notional exposure at `mark`.
    pub fn exposure(&self, mark: Price) -> Notional {
        mark.notional(self.qty)
    }

    /// Apply a fill. Returns the realized P&L produced by *this* fill, which is
    /// non-zero only when the fill reduces or flips an existing position.
    pub fn apply_fill(&mut self, side: Side, price: Price, qty: Qty, fee: Notional) -> Notional {
        let signed = Qty(side.sign() * qty.raw());
        self.volume += qty;
        self.fees_paid += fee;

        let realized = if self.qty.is_zero() {
            // Opening from flat.
            self.avg_price = price;
            Notional::ZERO
        } else if self.qty.is_positive() == signed.is_positive() {
            // Adding to the position: blend the cost basis.
            let old_notional = self.avg_price.notional(self.qty.abs());
            let new_notional = price.notional(qty);
            let total_qty = self.qty.abs() + qty;
            self.avg_price = Price(
                ((old_notional.raw() as i128 + new_notional.raw() as i128)
                    * crate::fixed::SCALE as i128
                    / total_qty.raw() as i128) as i64,
            );
            Notional::ZERO
        } else {
            // Reducing, closing, or flipping.
            let closing = self.qty.abs().min(qty);
            // A long closes profitably when it sells above its basis; a short
            // when it buys back below. The sign of the existing position
            // determines the direction, which is exactly `self.qty`'s sign.
            let per_unit = if self.qty.is_positive() {
                price - self.avg_price
            } else {
                self.avg_price - price
            };
            let realized = per_unit.notional(closing);

            if qty > self.qty.abs() {
                // Flipped through zero: the remainder opens a fresh position at
                // this fill's price.
                self.avg_price = price;
            }
            realized
        };

        self.qty += signed;
        if self.qty.is_zero() {
            self.avg_price = Price::ZERO;
        }
        self.realized_pnl += realized;
        realized
    }

    /// Cash settlement when a binary contract resolves. `outcome` is the payout
    /// per contract: 1.0 if the event happened, 0.0 if it did not.
    pub fn settle_binary(&mut self, outcome: Price) -> Notional {
        if self.qty.is_zero() {
            return Notional::ZERO;
        }
        let realized = if self.qty.is_positive() {
            (outcome - self.avg_price).notional(self.qty)
        } else {
            (self.avg_price - outcome).notional(self.qty.abs())
        };
        self.realized_pnl += realized;
        self.qty = Qty::ZERO;
        self.avg_price = Price::ZERO;
        realized
    }
}

/// One agent's book: cash plus positions across every instrument it touches.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Portfolio {
    pub agent_id: crate::AgentId,
    pub starting_cash: Notional,
    pub cash: Notional,
    pub positions: HashMap<InstrumentId, Position>,
}

impl Portfolio {
    pub fn new(agent_id: crate::AgentId, starting_cash: Notional) -> Self {
        Self {
            agent_id,
            starting_cash,
            cash: starting_cash,
            positions: HashMap::new(),
        }
    }

    pub fn position(&self, instrument: InstrumentId) -> Position {
        self.positions
            .get(&instrument)
            .copied()
            .unwrap_or_else(|| Position::new(instrument))
    }

    /// Record a fill: adjust cash by the traded notional and update the position.
    pub fn apply_fill(
        &mut self,
        instrument: InstrumentId,
        side: Side,
        price: Price,
        qty: Qty,
        fee: Notional,
    ) {
        let notional = price.notional(qty);
        // Buying spends cash, selling raises it; fees always cost.
        self.cash -= Notional(side.sign() * notional.raw());
        self.cash -= fee;
        self.positions
            .entry(instrument)
            .or_insert_with(|| Position::new(instrument))
            .apply_fill(side, price, qty, fee);
    }

    pub fn settle_binary(&mut self, instrument: InstrumentId, outcome: Price) {
        if let Some(pos) = self.positions.get_mut(&instrument) {
            let qty = pos.qty;
            if qty.is_zero() {
                return;
            }
            // Settlement pays out the outcome value for the whole position and
            // the basis was already paid in cash when the position opened.
            pos.settle_binary(outcome);
            self.cash += outcome.notional(qty);
        }
    }

    /// Total account value: cash plus the mark-to-market value of every position.
    pub fn equity(&self, marks: &HashMap<InstrumentId, Price>) -> Notional {
        self.positions.values().fold(self.cash, |acc, p| {
            match marks.get(&p.instrument) {
                Some(mark) => acc + mark.notional(p.qty),
                // No mark available (a halted or delisted instrument): fall back
                // to cost basis rather than silently valuing it at zero.
                None => acc + p.avg_price.notional(p.qty),
            }
        })
    }

    pub fn realized_pnl(&self) -> Notional {
        self.positions
            .values()
            .fold(Notional::ZERO, |a, p| a + p.realized_pnl)
    }

    pub fn unrealized_pnl(&self, marks: &HashMap<InstrumentId, Price>) -> Notional {
        self.positions.values().fold(Notional::ZERO, |a, p| {
            match marks.get(&p.instrument) {
                Some(m) => a + p.unrealized_pnl(*m),
                None => a,
            }
        })
    }

    /// Sum of |exposure| across positions — what a gross-exposure risk limit caps.
    pub fn gross_exposure(&self, marks: &HashMap<InstrumentId, Price>) -> Notional {
        self.positions.values().fold(Notional::ZERO, |a, p| {
            match marks.get(&p.instrument) {
                Some(m) => a + p.exposure(*m).abs(),
                None => a,
            }
        })
    }

    /// Signed sum of exposures — long-minus-short directional risk.
    pub fn net_exposure(&self, marks: &HashMap<InstrumentId, Price>) -> Notional {
        self.positions.values().fold(Notional::ZERO, |a, p| {
            match marks.get(&p.instrument) {
                Some(m) => a + p.exposure(*m),
                None => a,
            }
        })
    }

    pub fn total_fees(&self) -> Notional {
        self.positions
            .values()
            .fold(Notional::ZERO, |a, p| a + p.fees_paid)
    }
}

/// How a binary instrument's resolution maps to a payout.
pub fn binary_payout(settlement: Settlement, resolved_yes: bool) -> Option<Price> {
    match settlement {
        Settlement::Binary => Some(if resolved_yes { Price::ONE } else { Price::ZERO }),
        Settlement::Continuous => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn p(v: f64) -> Price {
        Price::from_f64(v)
    }
    fn q(v: f64) -> Qty {
        Qty::from_f64(v)
    }
    fn n(v: f64) -> Notional {
        Notional::from_f64(v)
    }

    #[test]
    fn opening_from_flat_sets_the_basis() {
        let mut pos = Position::new(1);
        let r = pos.apply_fill(Side::Buy, p(100.0), q(2.0), Notional::ZERO);
        assert_eq!(r, Notional::ZERO);
        assert_eq!(pos.qty, q(2.0));
        assert_eq!(pos.avg_price, p(100.0));
    }

    #[test]
    fn adding_to_a_long_blends_the_basis() {
        let mut pos = Position::new(1);
        pos.apply_fill(Side::Buy, p(100.0), q(1.0), Notional::ZERO);
        pos.apply_fill(Side::Buy, p(110.0), q(1.0), Notional::ZERO);
        assert_eq!(pos.avg_price, p(105.0));
        assert_eq!(pos.realized_pnl, Notional::ZERO);
    }

    #[test]
    fn closing_a_long_realizes_against_the_basis() {
        let mut pos = Position::new(1);
        pos.apply_fill(Side::Buy, p(100.0), q(2.0), Notional::ZERO);
        let r = pos.apply_fill(Side::Sell, p(110.0), q(2.0), Notional::ZERO);
        assert_eq!(r, n(20.0));
        assert!(pos.is_flat());
        assert_eq!(pos.avg_price, Price::ZERO);
    }

    #[test]
    fn closing_a_short_realizes_the_opposite_way() {
        let mut pos = Position::new(1);
        pos.apply_fill(Side::Sell, p(100.0), q(2.0), Notional::ZERO);
        // Buying back cheaper is a profit for a short.
        let r = pos.apply_fill(Side::Buy, p(90.0), q(2.0), Notional::ZERO);
        assert_eq!(r, n(20.0));
        assert!(pos.is_flat());
    }

    #[test]
    fn partial_close_realizes_proportionally_and_keeps_the_basis() {
        let mut pos = Position::new(1);
        pos.apply_fill(Side::Buy, p(100.0), q(4.0), Notional::ZERO);
        let r = pos.apply_fill(Side::Sell, p(105.0), q(1.0), Notional::ZERO);
        assert_eq!(r, n(5.0));
        assert_eq!(pos.qty, q(3.0));
        assert_eq!(pos.avg_price, p(100.0), "basis is unchanged by a partial close");
    }

    #[test]
    fn flipping_through_zero_realizes_only_the_closed_portion() {
        let mut pos = Position::new(1);
        pos.apply_fill(Side::Buy, p(100.0), q(5.0), Notional::ZERO);
        // Sell 8: closes 5 long at +10 each, opens 3 short at 110.
        let r = pos.apply_fill(Side::Sell, p(110.0), q(8.0), Notional::ZERO);
        assert_eq!(r, n(50.0), "only the 5 closed units realize");
        assert_eq!(pos.qty, q(-3.0));
        assert_eq!(pos.avg_price, p(110.0), "the new short opens at the fill price");
    }

    #[test]
    fn unrealized_pnl_tracks_the_mark() {
        let mut pos = Position::new(1);
        pos.apply_fill(Side::Buy, p(100.0), q(2.0), Notional::ZERO);
        assert_eq!(pos.unrealized_pnl(p(105.0)), n(10.0));
        assert_eq!(pos.unrealized_pnl(p(95.0)), n(-10.0));
    }

    #[test]
    fn binary_settlement_pays_one_or_zero() {
        let mut yes = Position::new(1);
        yes.apply_fill(Side::Buy, p(0.40), q(100.0), Notional::ZERO);
        assert_eq!(yes.settle_binary(Price::ONE), n(60.0));

        let mut no = Position::new(1);
        no.apply_fill(Side::Buy, p(0.40), q(100.0), Notional::ZERO);
        assert_eq!(no.settle_binary(Price::ZERO), n(-40.0));
    }

    #[test]
    fn portfolio_cash_moves_the_right_way() {
        let mut pf = Portfolio::new(1, n(10_000.0));
        pf.apply_fill(1, Side::Buy, p(100.0), q(10.0), n(1.0));
        assert_eq!(pf.cash, n(8_999.0), "spent 1000 plus a 1.00 fee");
        pf.apply_fill(1, Side::Sell, p(110.0), q(10.0), n(1.0));
        assert_eq!(pf.cash, n(10_098.0), "raised 1100 less a 1.00 fee");
    }

    #[test]
    fn equity_equals_cash_when_flat() {
        let mut pf = Portfolio::new(1, n(10_000.0));
        pf.apply_fill(1, Side::Buy, p(100.0), q(10.0), Notional::ZERO);
        pf.apply_fill(1, Side::Sell, p(100.0), q(10.0), Notional::ZERO);
        let marks = HashMap::from([(1, p(100.0))]);
        assert_eq!(pf.equity(&marks), n(10_000.0));
    }

    #[test]
    fn equity_reflects_open_position_marks() {
        let mut pf = Portfolio::new(1, n(10_000.0));
        pf.apply_fill(1, Side::Buy, p(100.0), q(10.0), Notional::ZERO);
        let marks = HashMap::from([(1, p(120.0))]);
        assert_eq!(pf.equity(&marks), n(10_200.0), "9000 cash + 1200 of stock");
    }

    #[test]
    fn short_exposure_is_negative_but_gross_is_not() {
        let mut pf = Portfolio::new(1, n(10_000.0));
        pf.apply_fill(1, Side::Sell, p(100.0), q(5.0), Notional::ZERO);
        let marks = HashMap::from([(1, p(100.0))]);
        assert_eq!(pf.net_exposure(&marks), n(-500.0));
        assert_eq!(pf.gross_exposure(&marks), n(500.0));
    }
}
