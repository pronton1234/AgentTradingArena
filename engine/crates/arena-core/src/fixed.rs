//! Fixed-point arithmetic for prices, quantities and notionals.
//!
//! All three are `i64` scaled by [`SCALE`] (1e8). Products are computed in
//! `i128` and scaled back down, so a $120,000 BTC price multiplied by a
//! 10,000-unit position cannot overflow.

use serde::{Deserialize, Deserializer, Serialize, Serializer};
use std::fmt;
use std::ops::{Add, AddAssign, Div, Mul, Neg, Sub, SubAssign};

/// Fixed-point scale: 8 decimal places, matching satoshi/wei-style precision
/// and comfortably finer than any tick size we trade.
pub const SCALE: i64 = 100_000_000;
const SCALE_I128: i128 = SCALE as i128;

macro_rules! fixed_type {
    ($name:ident, $doc:literal) => {
        #[doc = $doc]
        #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Default)]
        pub struct $name(pub i64);

        impl $name {
            pub const ZERO: Self = Self(0);
            pub const ONE: Self = Self(SCALE);

            /// Construct from a whole number of units.
            #[inline]
            pub const fn from_units(units: i64) -> Self {
                Self(units * SCALE)
            }

            /// Construct from raw scaled ticks. Prefer [`Self::from_f64`] or
            /// [`Self::from_units`] unless you already hold scaled integers.
            #[inline]
            pub const fn from_raw(raw: i64) -> Self {
                Self(raw)
            }

            #[inline]
            pub const fn raw(self) -> i64 {
                self.0
            }

            /// Convert from a float, rounding half away from zero. This is the
            /// only sanctioned entry point for external float data (CSV bars,
            /// JSON from exchanges).
            #[inline]
            pub fn from_f64(v: f64) -> Self {
                let scaled = v * SCALE as f64;
                Self(if scaled >= 0.0 {
                    (scaled + 0.5) as i64
                } else {
                    (scaled - 0.5) as i64
                })
            }

            #[inline]
            pub fn to_f64(self) -> f64 {
                self.0 as f64 / SCALE as f64
            }

            #[inline]
            pub fn abs(self) -> Self {
                Self(self.0.abs())
            }

            #[inline]
            pub fn is_zero(self) -> bool {
                self.0 == 0
            }

            #[inline]
            pub fn is_positive(self) -> bool {
                self.0 > 0
            }

            #[inline]
            pub fn is_negative(self) -> bool {
                self.0 < 0
            }

            #[inline]
            pub fn min(self, other: Self) -> Self {
                Self(self.0.min(other.0))
            }

            #[inline]
            pub fn max(self, other: Self) -> Self {
                Self(self.0.max(other.0))
            }

            /// Round down to the nearest multiple of `step`. Used to enforce
            /// tick and lot sizes; a `step` of zero is a no-op.
            #[inline]
            pub fn round_down_to(self, step: Self) -> Self {
                if step.0 <= 0 {
                    return self;
                }
                Self(self.0 - self.0.rem_euclid(step.0))
            }

            /// Round to the nearest multiple of `step`, halves away from zero.
            #[inline]
            pub fn round_to(self, step: Self) -> Self {
                if step.0 <= 0 {
                    return self;
                }
                let rem = self.0.rem_euclid(step.0);
                if rem * 2 >= step.0 {
                    Self(self.0 - rem + step.0)
                } else {
                    Self(self.0 - rem)
                }
            }

            /// Multiply by a dimensionless fixed-point factor.
            #[inline]
            pub fn scale_by(self, factor: Self) -> Self {
                Self(((self.0 as i128 * factor.0 as i128) / SCALE_I128) as i64)
            }

            /// Multiply by a plain float factor (for model coefficients that
            /// genuinely live in float space, e.g. a sqrt impact curve).
            #[inline]
            pub fn scale_f64(self, factor: f64) -> Self {
                Self::from_f64(self.to_f64() * factor)
            }

            /// Ratio of two values as a plain float. Returns 0.0 on a zero
            /// denominator rather than NaN, because every caller wants that.
            #[inline]
            pub fn ratio(self, other: Self) -> f64 {
                if other.0 == 0 {
                    0.0
                } else {
                    self.0 as f64 / other.0 as f64
                }
            }
        }

        impl Add for $name {
            type Output = Self;
            #[inline]
            fn add(self, rhs: Self) -> Self {
                Self(self.0 + rhs.0)
            }
        }
        impl Sub for $name {
            type Output = Self;
            #[inline]
            fn sub(self, rhs: Self) -> Self {
                Self(self.0 - rhs.0)
            }
        }
        impl Neg for $name {
            type Output = Self;
            #[inline]
            fn neg(self) -> Self {
                Self(-self.0)
            }
        }
        impl AddAssign for $name {
            #[inline]
            fn add_assign(&mut self, rhs: Self) {
                self.0 += rhs.0;
            }
        }
        impl SubAssign for $name {
            #[inline]
            fn sub_assign(&mut self, rhs: Self) {
                self.0 -= rhs.0;
            }
        }
        impl Mul<i64> for $name {
            type Output = Self;
            #[inline]
            fn mul(self, rhs: i64) -> Self {
                Self(self.0 * rhs)
            }
        }
        impl Div<i64> for $name {
            type Output = Self;
            #[inline]
            fn div(self, rhs: i64) -> Self {
                Self(self.0 / rhs)
            }
        }

        impl fmt::Debug for $name {
            fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
                write!(f, "{}({})", stringify!($name), self.to_f64())
            }
        }
        impl fmt::Display for $name {
            fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
                write!(f, "{}", self.to_f64())
            }
        }

        // Serialized as a float: the wire format is consumed by Go, Python and
        // TypeScript, none of which want to think about our scale factor.
        impl Serialize for $name {
            fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
                s.serialize_f64(self.to_f64())
            }
        }
        impl<'de> Deserialize<'de> for $name {
            fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
                Ok(Self::from_f64(f64::deserialize(d)?))
            }
        }
    };
}

fixed_type!(Price, "A price, fixed-point with 8 decimal places.");
fixed_type!(Qty, "A quantity of an instrument, fixed-point with 8 decimals.");
fixed_type!(
    Notional,
    "A cash amount in the quote currency, fixed-point with 8 decimals."
);

impl Price {
    /// Notional value of `qty` units at this price. Computed in `i128` so large
    /// positions in expensive instruments cannot overflow.
    #[inline]
    pub fn notional(self, qty: Qty) -> Notional {
        Notional(((self.0 as i128 * qty.0 as i128) / SCALE_I128) as i64)
    }
}

impl Notional {
    /// How many units of an instrument this cash amount buys at `price`.
    #[inline]
    pub fn units_at(self, price: Price) -> Qty {
        if price.0 == 0 {
            return Qty::ZERO;
        }
        Qty(((self.0 as i128 * SCALE_I128) / price.0 as i128) as i64)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use proptest::prelude::*;

    #[test]
    fn roundtrips_through_f64() {
        for v in [0.0, 1.0, -1.0, 123.456_789_01, 99_999.5, -0.000_000_01] {
            let p = Price::from_f64(v);
            assert!((p.to_f64() - v).abs() < 1e-8, "{v} -> {p}");
        }
    }

    #[test]
    fn notional_is_exact_for_representable_values() {
        let p = Price::from_f64(65_000.25);
        let q = Qty::from_f64(1.5);
        assert_eq!(p.notional(q), Notional::from_f64(97_500.375));
    }

    #[test]
    fn notional_survives_large_positions() {
        // 120k BTC * 10k units would overflow i64 at 1e8 scale if computed
        // without the i128 widening.
        let p = Price::from_f64(120_000.0);
        let q = Qty::from_f64(10_000.0);
        assert_eq!(p.notional(q), Notional::from_f64(1_200_000_000.0));
    }

    #[test]
    fn round_down_respects_tick_size() {
        let tick = Price::from_f64(0.01);
        assert_eq!(Price::from_f64(10.017).round_down_to(tick), Price::from_f64(10.01));
        assert_eq!(Price::from_f64(10.0).round_down_to(tick), Price::from_f64(10.0));
    }

    #[test]
    fn round_down_of_negative_stays_below() {
        let tick = Price::from_f64(0.01);
        let r = Price::from_f64(-10.017).round_down_to(tick);
        assert!(r <= Price::from_f64(-10.017));
        assert_eq!(r, Price::from_f64(-10.02));
    }

    #[test]
    fn units_at_inverts_notional() {
        let p = Price::from_f64(2_500.0);
        let n = Notional::from_f64(10_000.0);
        assert_eq!(n.units_at(p), Qty::from_f64(4.0));
    }

    proptest! {
        #[test]
        fn add_sub_is_identity(a in -1_000_000_000i64..1_000_000_000, b in -1_000_000_000i64..1_000_000_000) {
            let (a, b) = (Price(a), Price(b));
            prop_assert_eq!((a + b) - b, a);
        }

        #[test]
        fn round_down_is_idempotent(v in -1_000_000_000i64..1_000_000_000, step in 1i64..1_000_000) {
            let (v, step) = (Price(v), Price(step));
            let once = v.round_down_to(step);
            prop_assert_eq!(once.round_down_to(step), once);
            prop_assert!(once <= v);
            prop_assert!(v - once < step);
        }

        #[test]
        fn notional_is_commutative_in_scale(p in 1i64..1_000_000_000_000, q in 1i64..1_000_000_000) {
            let n1 = Price(p).notional(Qty(q));
            let n2 = Price(q).notional(Qty(p));
            prop_assert_eq!(n1, n2);
        }
    }
}
