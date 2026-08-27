import { describe, expect, it } from "vitest";
import { backtestsLeft, currentPlan, remainingLabel } from "./plans";
import { UNMETERED, type Billing, type Plan } from "../api/types";

const free: Plan = {
  tier: "free",
  name: "Free",
  price_cents: 0,
  pitch: "",
  backtests_per_month: UNMETERED,
  backtests_ever: 1,
  can_author: false,
  agents: 0,
  can_duel: false,
  features: [],
};

const pro: Plan = {
  ...free,
  tier: "pro",
  name: "Pro",
  price_cents: 1200,
  backtests_per_month: 100,
  backtests_ever: UNMETERED,
  can_author: true,
  agents: 10,
  can_duel: true,
};

const unlimited: Plan = {
  ...pro,
  tier: "unlimited",
  name: "Unlimited",
  backtests_per_month: UNMETERED,
  backtests_ever: UNMETERED,
  agents: UNMETERED,
};

const usage = (ever: number, month: number) => ({
  backtests_ever: ever,
  backtests_this_month: month,
  agents: 0,
});

describe("backtestsLeft", () => {
  it("counts the free plan against its lifetime, not the month", () => {
    expect(backtestsLeft(free, usage(0, 0))).toBe(1);
    expect(backtestsLeft(free, usage(1, 1))).toBe(0);
    // The month rolling over must not hand back the single free run.
    expect(backtestsLeft(free, usage(1, 0))).toBe(0);
  });

  it("counts a paid plan against the month, ignoring the lifetime total", () => {
    expect(backtestsLeft(pro, usage(9_999, 0))).toBe(100);
    expect(backtestsLeft(pro, usage(9_999, 40))).toBe(60);
    expect(backtestsLeft(pro, usage(9_999, 100))).toBe(0);
  });

  it("never returns a negative count", () => {
    // The server is the authority; a client-side count can lag behind a run
    // that has already been recorded, and "-2 left" helps nobody.
    expect(backtestsLeft(free, usage(5, 5))).toBe(0);
    expect(backtestsLeft(pro, usage(0, 250))).toBe(0);
  });

  it("returns null rather than a number when nothing is counted", () => {
    expect(backtestsLeft(unlimited, usage(1_000_000, 1_000_000))).toBeNull();
    expect(backtestsLeft(undefined, usage(0, 0))).toBeNull();
    expect(backtestsLeft(free, undefined)).toBeNull();
  });

  it("never lets the sentinel reach arithmetic", () => {
    for (const plan of [free, pro, unlimited]) {
      const left = backtestsLeft(plan, usage(3, 3));
      expect(left === null || left >= 0).toBe(true);
      expect(left).not.toBe(UNMETERED);
    }
  });
});

describe("remainingLabel", () => {
  it("reads as a sentence, singular and plural", () => {
    expect(remainingLabel(free, usage(0, 0))).toBe("1 backtest left");
    expect(remainingLabel(pro, usage(0, 98))).toBe("2 backtests left");
    expect(remainingLabel(free, usage(1, 1))).toBe("no backtests left");
  });

  it("says nothing at all on an uncounted plan", () => {
    expect(remainingLabel(unlimited, usage(50, 50))).toBeNull();
  });
});

describe("currentPlan", () => {
  const billing: Billing = { plans: [free, pro, unlimited], enabled: true, tier: "pro" };

  it("finds the plan somebody is on", () => {
    expect(currentPlan(billing)?.name).toBe("Pro");
  });

  it("returns nothing for a tier this build does not know", () => {
    // A rolled-back deploy, or a price added in Stripe with no entry here. The
    // page must render without it rather than throwing.
    expect(currentPlan({ ...billing, tier: "platinum" })).toBeUndefined();
    expect(currentPlan(null)).toBeUndefined();
  });
});
