#include "arena/metrics.h"

#include <algorithm>
#include <cmath>
#include <limits>
#include <vector>

namespace arena {
namespace {

// Returns are simple (not log) returns, because that is what compounds into the
// equity curve the user sees on the chart.
std::vector<double> period_returns(const double* equity, std::size_t n) {
  std::vector<double> r;
  if (n < 2) return r;
  r.reserve(n - 1);
  for (std::size_t i = 1; i < n; ++i) {
    if (equity[i - 1] == 0.0) {
      r.push_back(0.0);
    } else {
      r.push_back(equity[i] / equity[i - 1] - 1.0);
    }
  }
  return r;
}

double mean(const std::vector<double>& v) {
  if (v.empty()) return 0.0;
  double s = 0.0;
  for (double x : v) s += x;
  return s / static_cast<double>(v.size());
}

// Sample standard deviation (n-1). With n-1 a single return has undefined
// volatility, which is correct: you cannot estimate dispersion from one point.
double stddev(const std::vector<double>& v, double m) {
  if (v.size() < 2) return 0.0;
  double s = 0.0;
  for (double x : v) {
    const double d = x - m;
    s += d * d;
  }
  return std::sqrt(s / static_cast<double>(v.size() - 1));
}

// Downside deviation: only returns below the target contribute. Note the
// denominator is still the full count, which is the standard Sortino
// definition — dividing by the count of negative returns only would make a
// strategy look better the more rarely it loses.
double downside_dev(const std::vector<double>& v, double target) {
  if (v.size() < 2) return 0.0;
  double s = 0.0;
  for (double x : v) {
    const double d = std::min(0.0, x - target);
    s += d * d;
  }
  return std::sqrt(s / static_cast<double>(v.size() - 1));
}

}  // namespace

double max_drawdown(const double* equity, std::size_t n) {
  if (equity == nullptr || n == 0) return 0.0;
  double peak = equity[0];
  double worst = 0.0;
  for (std::size_t i = 0; i < n; ++i) {
    peak = std::max(peak, equity[i]);
    if (peak > 0.0) {
      worst = std::max(worst, (peak - equity[i]) / peak);
    }
  }
  return worst;
}

Metrics compute_metrics(const double* equity, std::size_t n_equity,
                        const double* trade_pnl, std::size_t n_trades,
                        const MetricsParams& params) {
  Metrics m{};
  m.num_periods = static_cast<long long>(n_equity);
  m.num_trades = static_cast<long long>(n_trades);
  if (equity == nullptr || n_equity < 2) return m;

  const double start = equity[0];
  const double end = equity[n_equity - 1];
  if (start != 0.0) m.total_return = end / start - 1.0;

  const auto rets = period_returns(equity, n_equity);
  const double ppy = params.periods_per_year > 0.0 ? params.periods_per_year : 252.0;
  const double years = static_cast<double>(rets.size()) / ppy;

  // CAGR is undefined if the account was wiped out or ran for no time; report a
  // total loss as -100% rather than producing a NaN that poisons the leaderboard.
  if (years > 0.0 && start > 0.0) {
    if (end <= 0.0) {
      m.cagr = -1.0;
    } else {
      m.cagr = std::pow(end / start, 1.0 / years) - 1.0;
    }
  }

  const double mu = mean(rets);
  const double sd = stddev(rets, mu);
  m.volatility = sd * std::sqrt(ppy);

  // Per-period risk-free rate, de-annualised by compounding rather than
  // division — at 8760 periods/year the difference is not negligible.
  const double rf_period =
      params.risk_free_rate != 0.0 ? std::pow(1.0 + params.risk_free_rate, 1.0 / ppy) - 1.0 : 0.0;

  if (sd > 0.0) m.sharpe = (mu - rf_period) / sd * std::sqrt(ppy);
  const double dd = downside_dev(rets, rf_period);
  if (dd > 0.0) m.sortino = (mu - rf_period) / dd * std::sqrt(ppy);

  m.max_drawdown = max_drawdown(equity, n_equity);

  // Longest stretch spent below a previous peak, in periods. A strategy with a
  // shallow but permanent drawdown is a different animal from one that recovers.
  {
    double peak = equity[0];
    std::size_t peak_idx = 0;
    double longest = 0.0;
    for (std::size_t i = 0; i < n_equity; ++i) {
      if (equity[i] >= peak) {
        peak = equity[i];
        peak_idx = i;
      } else {
        longest = std::max(longest, static_cast<double>(i - peak_idx));
      }
    }
    m.max_drawdown_duration_periods = longest;
  }

  if (m.max_drawdown > 0.0) m.calmar = m.cagr / m.max_drawdown;

  if (trade_pnl != nullptr && n_trades > 0) {
    double gross_win = 0.0, gross_loss = 0.0, total = 0.0;
    long long wins = 0, losses = 0;
    double best = -std::numeric_limits<double>::infinity();
    double worst = std::numeric_limits<double>::infinity();
    for (std::size_t i = 0; i < n_trades; ++i) {
      const double p = trade_pnl[i];
      total += p;
      best = std::max(best, p);
      worst = std::min(worst, p);
      if (p > 0.0) {
        gross_win += p;
        ++wins;
      } else if (p < 0.0) {
        gross_loss += -p;
        ++losses;
      }
      // Exactly-zero trades count toward neither, but still toward the total.
    }
    m.win_rate = static_cast<double>(wins) / static_cast<double>(n_trades);
    m.avg_win = wins > 0 ? gross_win / static_cast<double>(wins) : 0.0;
    m.avg_loss = losses > 0 ? gross_loss / static_cast<double>(losses) : 0.0;
    m.best_trade = best;
    m.worst_trade = worst;
    m.expectancy = total / static_cast<double>(n_trades);
    // A strategy that never lost has infinite profit factor; report it as
    // infinity honestly rather than dividing by zero and hoping.
    m.profit_factor = gross_loss > 0.0
                          ? gross_win / gross_loss
                          : (gross_win > 0.0 ? std::numeric_limits<double>::infinity() : 0.0);
  }

  return m;
}

}  // namespace arena
