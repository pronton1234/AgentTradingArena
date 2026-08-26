// Standalone C++ tests. Deliberately dependency-free: the point is that the
// kernels can be verified without Rust, Cargo, or a test framework in the way.

#include <cmath>
#include <cstdio>
#include <vector>

#include "arena/fills.h"
#include "arena/metrics.h"

static int failures = 0;

#define CHECK(cond)                                                     \
  do {                                                                  \
    if (!(cond)) {                                                      \
      std::printf("FAIL %s:%d  %s\n", __FILE__, __LINE__, #cond);       \
      ++failures;                                                       \
    }                                                                   \
  } while (0)

#define CHECK_NEAR(a, b, tol)                                                   \
  do {                                                                          \
    const double _a = (a), _b = (b);                                            \
    if (std::fabs(_a - _b) > (tol)) {                                           \
      std::printf("FAIL %s:%d  %s (%g) != %s (%g)\n", __FILE__, __LINE__, #a,   \
                  _a, #b, _b);                                                  \
      ++failures;                                                               \
    }                                                                           \
  } while (0)

static arena::FillParams plain_params() {
  // half_spread, impact_coef, volatility, taker_fee, maker_fee, latency_ms,
  // participation_cap, reference_volume, periods_per_year
  return arena::FillParams{0.0005, 0.0, 0.6, 0.0, 0.0, 0.0, 0.0, 0.0, 365.0};
}

int main() {
  // A buy pays the ask, a sell receives the bid. Never the mid.
  {
    const auto p = plain_params();
    const auto buy = arena::fill_against_bar(true, 1.0, 0.0, 100.0, p);
    const auto sell = arena::fill_against_bar(false, 1.0, 0.0, 100.0, p);
    CHECK(buy.avg_price > 100.0);
    CHECK(sell.avg_price < 100.0);
    CHECK_NEAR(buy.slippage_bps, 5.0, 1e-9);
    CHECK_NEAR(sell.slippage_bps, 5.0, 1e-9);
  }

  // Walking a ladder averages across the levels consumed.
  {
    const std::vector<arena::Level> levels{{100.0, 1.0}, {102.0, 1.0}};
    auto p = plain_params();
    const auto out = arena::fill_against_ladder(levels.data(), levels.size(), true, 2.0, 0.0, p);
    CHECK_NEAR(out.filled_qty, 2.0, 1e-12);
    CHECK_NEAR(out.avg_price, 101.0, 1e-12);
  }

  // The ladder runs out: partial fill, remainder reported honestly.
  {
    const std::vector<arena::Level> levels{{100.0, 1.0}};
    auto p = plain_params();
    const auto out = arena::fill_against_ladder(levels.data(), levels.size(), true, 5.0, 0.0, p);
    CHECK_NEAR(out.filled_qty, 1.0, 1e-12);
    CHECK_NEAR(out.unfilled_qty, 4.0, 1e-12);
  }

  // Square-root impact: 4x size costs 2x, not 4x.
  {
    arena::FillParams p{0.0, 0.5, 0.6, 0.0, 0.0, 0.0, 0.0, 10000.0, 365.0};
    const double a = arena::impact_frac(100.0, p);
    const double b = arena::impact_frac(400.0, p);
    CHECK_NEAR(b / a, 2.0, 1e-12);
  }

  // A near-empty interval must not produce an absurd impact. This shipped
  // broken: a live session's first fills came back 6% through the touch
  // because the participation ratio blew past 100 on a quiet 8-second bar.
  {
    arena::FillParams p{0.0, 0.5, 0.6, 0.0, 0.0, 0.0, 0.0, 0.0001, 365.0};
    const double f = arena::impact_frac(10.0, p);
    CHECK(f <= 0.25 + 1e-12);
    CHECK(f > 0.0);
  }

  // Participation is capped at 1, so trading 10x an interval's volume costs
  // the same as trading all of it rather than sqrt(10) times as much.
  {
    arena::FillParams p{0.0, 0.5, 0.05, 0.0, 0.0, 0.0, 0.0, 100.0, 365.0};
    CHECK_NEAR(arena::impact_frac(100.0, p), arena::impact_frac(1000.0, p), 1e-12);
  }

  // Drawdown measures from the running peak, not the start.
  {
    const std::vector<double> eq{100.0, 120.0, 90.0, 110.0};
    CHECK_NEAR(arena::max_drawdown(eq.data(), eq.size()), 0.25, 1e-12);
  }

  // A wiped-out account is -100%, not NaN.
  {
    const std::vector<double> eq{100.0, 50.0, 0.0};
    arena::MetricsParams mp{365.0, 0.0};
    const auto m = arena::compute_metrics(eq.data(), eq.size(), nullptr, 0, mp);
    CHECK_NEAR(m.cagr, -1.0, 1e-12);
    CHECK(!std::isnan(m.sharpe));
  }

  // Sharpe of a perfectly flat curve is zero, not a division by zero.
  {
    const std::vector<double> eq(50, 100.0);
    arena::MetricsParams mp{365.0, 0.0};
    const auto m = arena::compute_metrics(eq.data(), eq.size(), nullptr, 0, mp);
    CHECK_NEAR(m.sharpe, 0.0, 1e-12);
    CHECK_NEAR(m.volatility, 0.0, 1e-12);
  }

  if (failures == 0) {
    std::printf("all C++ kernel tests passed\n");
    return 0;
  }
  std::printf("%d C++ kernel test(s) failed\n", failures);
  return 1;
}
