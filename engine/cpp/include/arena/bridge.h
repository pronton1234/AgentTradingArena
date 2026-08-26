// Thin shim between cxx-generated types and the hand-written kernels.
//
// The kernels in fills.h / metrics.h deliberately know nothing about Rust: they
// take plain pointers and structs, so they compile and test standalone under
// CMake. This shim is the only file that sees both worlds.

#pragma once

#include "rust/cxx.h"
#include "arena-kernels/src/ffi.rs.h"

namespace arena_ffi {

FfiFillOutcome fill_against_ladder(rust::Slice<const FfiLevel> levels, bool is_buy,
                                   double qty, double limit_price,
                                   const FfiFillParams& params);

FfiFillOutcome fill_against_bar(bool is_buy, double qty, double limit_price,
                                double reference_price, const FfiFillParams& params);

FfiMetrics compute_metrics(rust::Slice<const double> equity,
                           rust::Slice<const double> trade_pnl,
                           const FfiMetricsParams& params);

double max_drawdown(rust::Slice<const double> equity);
double latency_drift_frac(const FfiFillParams& params);
double impact_frac(double qty, const FfiFillParams& params);

}  // namespace arena_ffi
