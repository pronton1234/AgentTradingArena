#include "arena/bridge.h"

#include <vector>

#include "arena/fills.h"
#include "arena/metrics.h"

namespace arena_ffi {
namespace {

arena::FillParams to_native(const FfiFillParams& p) {
  return arena::FillParams{p.half_spread_frac,  p.impact_coef,     p.volatility,
                           p.taker_fee_frac,    p.maker_fee_frac,  p.latency_ms,
                           p.participation_cap, p.reference_volume, p.periods_per_year};
}

FfiFillOutcome from_native(const arena::FillOutcome& o) {
  return FfiFillOutcome{o.filled_qty, o.avg_price, o.fee, o.slippage_bps, o.unfilled_qty};
}

}  // namespace

FfiFillOutcome fill_against_ladder(rust::Slice<const FfiLevel> levels, bool is_buy,
                                   double qty, double limit_price,
                                   const FfiFillParams& params) {
  // FfiLevel and arena::Level are layout-identical, but copying keeps the two
  // definitions independent so a field added on one side is a compile error
  // rather than a silent misread.
  std::vector<arena::Level> native;
  native.reserve(levels.size());
  for (const auto& l : levels) native.push_back(arena::Level{l.price, l.qty});

  const auto native_params = to_native(params);
  return from_native(arena::fill_against_ladder(native.data(), native.size(), is_buy,
                                                qty, limit_price, native_params));
}

FfiFillOutcome fill_against_bar(bool is_buy, double qty, double limit_price,
                                double reference_price, const FfiFillParams& params) {
  const auto native_params = to_native(params);
  return from_native(
      arena::fill_against_bar(is_buy, qty, limit_price, reference_price, native_params));
}

FfiMetrics compute_metrics(rust::Slice<const double> equity,
                           rust::Slice<const double> trade_pnl,
                           const FfiMetricsParams& params) {
  const arena::MetricsParams native_params{params.periods_per_year, params.risk_free_rate};
  const arena::Metrics m = arena::compute_metrics(
      equity.data(), equity.size(), trade_pnl.data(), trade_pnl.size(), native_params);
  return FfiMetrics{m.total_return,
                    m.cagr,
                    m.volatility,
                    m.sharpe,
                    m.sortino,
                    m.max_drawdown,
                    m.max_drawdown_duration_periods,
                    m.calmar,
                    m.win_rate,
                    m.profit_factor,
                    m.avg_win,
                    m.avg_loss,
                    m.best_trade,
                    m.worst_trade,
                    m.expectancy,
                    m.num_trades,
                    m.num_periods};
}

double max_drawdown(rust::Slice<const double> equity) {
  return arena::max_drawdown(equity.data(), equity.size());
}

double latency_drift_frac(const FfiFillParams& params) {
  const auto p = to_native(params);
  return arena::latency_drift_frac(p);
}

double impact_frac(double qty, const FfiFillParams& params) {
  const auto p = to_native(params);
  return arena::impact_frac(qty, p);
}

}  // namespace arena_ffi
