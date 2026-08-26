// Fill simulation kernel.
//
// This is the only place in the platform that decides what price an order
// actually gets. The backtest replay and the live paper arena both call it, so
// a strategy cannot look good in a backtest by being handed fills it would
// never receive live.
//
// The model has three components, applied in order:
//   1. Spread crossing   — you buy at the ask, not the mid. Always.
//   2. Depth walking     — a large order eats successive levels of the ladder.
//   3. Market impact     — the square-root law: cost grows with the square root
//                          of participation rate, not linearly. This is the
//                          standard Almgren-Chriss form and it matters, because
//                          a linear model wildly overpenalises small orders and
//                          underpenalises large ones.
//   4. Latency drift     — an adverse price move proportional to sigma*sqrt(t),
//                          representing the market moving away while your order
//                          is in flight.

#pragma once

#include <cstdint>
#include <cstddef>

namespace arena {

// A price level in the visible ladder. Quantities are aggregate at that price.
struct Level {
  double price;
  double qty;
};

// Model coefficients. All rates are fractional (0.0005 == 5 bps) except where a
// field name says otherwise.
struct FillParams {
  // Half-spread applied when no explicit ladder is available, as a fraction of
  // the reference price.
  double half_spread_frac;
  // Coefficient on the square-root impact term. Typical calibrated values sit
  // between 0.3 and 1.0 for liquid markets.
  double impact_coef;
  // Annualised volatility of the instrument, used by the impact and latency
  // terms. Passing 0 disables both.
  double volatility;
  // One-way taker fee as a fraction of notional.
  double taker_fee_frac;
  // Maker rebate/fee as a fraction of notional (positive means you pay).
  double maker_fee_frac;
  // Simulated order-to-exchange latency in milliseconds.
  double latency_ms;
  // Maximum fraction of the reference volume a single order may consume. Orders
  // above this are partially filled — the honest alternative to pretending
  // infinite liquidity exists.
  double participation_cap;
  // Reference volume for the interval (e.g. the bar's volume). Zero means the
  // participation cap and impact terms are skipped.
  double reference_volume;
  // How many of these intervals make a year: 365 for daily crypto bars, 252 for
  // daily equity bars, 1,051,200 for 30-second ticks.
  //
  // This exists so the impact term can compare like with like. `volatility` is
  // annualised, `reference_volume` is one interval's, and multiplying them
  // directly overstates impact by the square root of this number — about 19x on
  // daily bars and over a thousand on 30-second ones.
  double periods_per_year;
};

// Result of a simulated fill.
struct FillOutcome {
  double filled_qty;
  double avg_price;
  double fee;
  // Realised slippage against the reference price, in basis points. Signed so
  // that positive always means "worse than reference" regardless of side.
  double slippage_bps;
  // Quantity that could not be filled because the ladder ran out or the
  // participation cap bound.
  double unfilled_qty;
};

// Fill an aggressive order by walking a real ladder.
//
// `levels` must be sorted best-first for the side being taken (ascending price
// for a buy, descending for a sell). `is_buy` selects the direction.
// `limit_price` of <= 0 means a market order.
FillOutcome fill_against_ladder(const Level* levels, std::size_t n_levels,
                                bool is_buy, double qty, double limit_price,
                                const FillParams& params);

// Fill an order when only bar data is available: synthesize a spread around
// `reference_price` and apply the impact and latency terms. This is the path a
// daily/hourly OHLCV backtest takes.
FillOutcome fill_against_bar(bool is_buy, double qty, double limit_price,
                            double reference_price, const FillParams& params);

// The adverse price drift, as a fraction of price, expected while an order is in
// flight. Exposed separately so the Rust reference implementation can be checked
// against it in isolation.
double latency_drift_frac(const FillParams& params);

// The square-root market-impact cost as a fraction of price for filling `qty`
// against `reference_volume`.
double impact_frac(double qty, const FillParams& params);

}  // namespace arena
