#include "arena/fills.h"

#include <algorithm>
#include <cmath>

namespace arena {
namespace {

// Milliseconds in a trading year, used to convert an annualised volatility into
// the volatility over a latency window. 365 days is right for crypto and close
// enough for equities given that latency terms are a second-order effect.
constexpr double kMillisPerYear = 365.0 * 24.0 * 60.0 * 60.0 * 1000.0;

// The most a single fill may be moved by market impact, as a fraction of price.
// Well above anything a sane order produces, and far below the runaway values
// an unbounded square-root term generates on a near-zero volume interval.
constexpr double kMaxImpactFrac = 0.25;

inline double sign_for(bool is_buy) { return is_buy ? 1.0 : -1.0; }

// A buy is willing to pay up to its limit; a sell is willing to receive down to
// it. A non-positive limit means "market order, any price".
inline bool acceptable(bool is_buy, double price, double limit_price) {
  if (limit_price <= 0.0) return true;
  return is_buy ? (price <= limit_price) : (price >= limit_price);
}

}  // namespace

double latency_drift_frac(const FillParams& params) {
  if (params.latency_ms <= 0.0 || params.volatility <= 0.0) return 0.0;
  // sigma scales with the square root of time, so a 100ms window costs
  // sigma * sqrt(0.1s / 1yr). Small, but it is the difference between a
  // strategy that "works" at zero latency and one that survives contact with
  // an exchange.
  return params.volatility * std::sqrt(params.latency_ms / kMillisPerYear);
}

double impact_frac(double qty, const FillParams& params) {
  if (params.reference_volume <= 0.0 || params.impact_coef <= 0.0 ||
      params.volatility <= 0.0 || qty <= 0.0) {
    return 0.0;
  }
  // The square-root law is calibrated for participation well under 1. Past
  // that it is extrapolation, and the arithmetic stops meaning anything: a
  // quiet interval with almost no volume makes the denominator tiny, the ratio
  // enormous, and the "impact" larger than the price itself.
  //
  // Two clamps. Participation is capped at 1 — you cannot meaningfully trade
  // more than an interval's entire volume, and the participation cap should
  // have bound first anyway. And the resulting cost is capped outright,
  // because no realistic single fill walks the market a quarter of the way
  // down, and a model that says otherwise is reporting a bug as a price.
  const double participation = std::min(1.0, qty / params.reference_volume);
  // De-annualise the volatility onto the interval the volume was measured over.
  // Without this the two inputs are in different units and the model reports a
  // 2% cost for consuming four-tenths of one percent of a day's volume.
  double sigma = params.volatility;
  if (params.periods_per_year > 1.0) {
    sigma /= std::sqrt(params.periods_per_year);
  }
  const double cost = params.impact_coef * sigma * std::sqrt(participation);
  return std::min(cost, kMaxImpactFrac);
}

FillOutcome fill_against_ladder(const Level* levels, std::size_t n_levels,
                                bool is_buy, double qty, double limit_price,
                                const FillParams& params) {
  FillOutcome out{0.0, 0.0, 0.0, 0.0, qty};
  if (qty <= 0.0 || n_levels == 0 || levels == nullptr) return out;

  const double reference = levels[0].price;

  // The participation cap binds before anything trades: an order for 10x the
  // interval's volume does not get to walk an imaginary ladder.
  double budget = qty;
  if (params.participation_cap > 0.0 && params.reference_volume > 0.0) {
    budget = std::min(budget, params.participation_cap * params.reference_volume);
  }

  double notional = 0.0;
  double filled = 0.0;
  for (std::size_t i = 0; i < n_levels && filled < budget; ++i) {
    if (!acceptable(is_buy, levels[i].price, limit_price)) break;
    const double take = std::min(budget - filled, levels[i].qty);
    if (take <= 0.0) continue;
    notional += take * levels[i].price;
    filled += take;
  }

  if (filled <= 0.0) return out;

  double avg = notional / filled;

  // Impact and latency push the average price against the taker. Walking the
  // ladder already captures the visible cost; these terms capture the invisible
  // one — the liquidity that steps away as you trade.
  const double adverse = impact_frac(filled, params) + latency_drift_frac(params);
  avg *= (1.0 + sign_for(is_buy) * adverse);

  // A limit order can never fill through its limit, however much slippage the
  // model wants to add. Clamping here rather than rejecting keeps the fill but
  // caps the damage, which is what a real exchange does.
  if (limit_price > 0.0) {
    avg = is_buy ? std::min(avg, limit_price) : std::max(avg, limit_price);
  }

  out.filled_qty = filled;
  out.avg_price = avg;
  out.fee = std::abs(avg * filled) * params.taker_fee_frac;
  out.slippage_bps = sign_for(is_buy) * (avg - reference) / reference * 10000.0;
  out.unfilled_qty = qty - filled;
  return out;
}

FillOutcome fill_against_bar(bool is_buy, double qty, double limit_price,
                            double reference_price, const FillParams& params) {
  FillOutcome out{0.0, 0.0, 0.0, 0.0, qty};
  if (qty <= 0.0 || reference_price <= 0.0) return out;

  double budget = qty;
  if (params.participation_cap > 0.0 && params.reference_volume > 0.0) {
    budget = std::min(budget, params.participation_cap * params.reference_volume);
  }
  if (budget <= 0.0) return out;

  // Cross the spread, then pay impact and latency on top.
  const double adverse = params.half_spread_frac + impact_frac(budget, params) +
                         latency_drift_frac(params);
  double price = reference_price * (1.0 + sign_for(is_buy) * adverse);

  // A limit order that the market never reaches simply does not fill.
  if (limit_price > 0.0 && !acceptable(is_buy, price, limit_price)) {
    return out;
  }

  out.filled_qty = budget;
  out.avg_price = price;
  out.fee = std::abs(price * budget) * params.taker_fee_frac;
  out.slippage_bps =
      sign_for(is_buy) * (price - reference_price) / reference_price * 10000.0;
  out.unfilled_qty = qty - budget;
  return out;
}

}  // namespace arena
