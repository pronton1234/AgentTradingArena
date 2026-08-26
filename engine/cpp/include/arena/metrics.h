// Performance metrics kernel.
//
// Operates on an equity curve sampled at a fixed frequency plus the realised
// P&L of each closed trade. Kept separate from the fill kernel because it runs
// once per backtest rather than once per order, and because the frontend wants
// the same numbers computed the same way for live sessions.

#pragma once

#include <cstddef>

namespace arena {

struct MetricsParams {
  // Sampling frequency of the equity curve, in periods per year. 252 for daily
  // equity bars, 365 for daily crypto, 8760 for hourly crypto.
  double periods_per_year;
  // Annualised risk-free rate as a fraction.
  double risk_free_rate;
};

struct Metrics {
  double total_return;
  double cagr;
  double volatility;       // annualised
  double sharpe;
  double sortino;
  double max_drawdown;     // positive fraction, e.g. 0.23 for a 23% drawdown
  double max_drawdown_duration_periods;
  double calmar;
  double win_rate;
  double profit_factor;
  double avg_win;
  double avg_loss;
  double best_trade;
  double worst_trade;
  double expectancy;
  long long num_trades;
  long long num_periods;
};

// `equity` is the account value sampled at each period; `trade_pnl` is the
// realised P&L of each closed trade.
Metrics compute_metrics(const double* equity, std::size_t n_equity,
                        const double* trade_pnl, std::size_t n_trades,
                        const MetricsParams& params);

// Peak-to-trough drawdown as a positive fraction. Exposed for the differential
// tests, which check the pieces as well as the whole.
double max_drawdown(const double* equity, std::size_t n);

}  // namespace arena
