/**
 * Reading a plan's limits without letting the sentinel escape into the page.
 *
 * `-1` means "not enforced". It is an ordinary number, so every arithmetic path
 * that forgets to check it produces a plausible-looking wrong answer rather
 * than an error — "-1 backtests left" is the obvious one, and "99 backtests
 * left" on an unlimited plan is the one nobody notices.
 */

import { UNMETERED, type Billing, type BillingUsage, type Plan } from "../api/types";

/**
 * How many runs remain, or null when the plan does not count them.
 *
 * The lifetime cap is checked before the monthly one because that is the order
 * the server applies them: a free account has used its single run forever, and
 * a monthly figure would say "1 left" on the 1st of next month.
 */
export function backtestsLeft(plan: Plan | undefined, usage: BillingUsage | undefined): number | null {
  if (!plan || !usage) return null;
  if (plan.backtests_ever !== UNMETERED) {
    return Math.max(0, plan.backtests_ever - usage.backtests_ever);
  }
  if (plan.backtests_per_month !== UNMETERED) {
    return Math.max(0, plan.backtests_per_month - usage.backtests_this_month);
  }
  return null;
}

/** The plan somebody is currently on, if it is one this build knows. */
export function currentPlan(billing: Billing | null): Plan | undefined {
  return billing?.plans.find((p) => p.tier === billing.tier);
}

/** "3 backtests left" — or null when there is nothing to count. */
export function remainingLabel(plan: Plan | undefined, usage: BillingUsage | undefined): string | null {
  const left = backtestsLeft(plan, usage);
  if (left === null) return null;
  if (left === 0) return "no backtests left";
  return `${left} backtest${left === 1 ? "" : "s"} left`;
}
