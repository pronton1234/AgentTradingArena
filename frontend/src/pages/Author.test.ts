import { describe, expect, it } from "vitest";
import { describeAction, suggestName } from "./Author";

describe("describing an action in plain language", () => {
  it("says what an order actually does", () => {
    expect(describeAction({ type: "place_order", side: "buy", qty: 0.21, symbol: "BTC-USD" })).toBe(
      "buy 0.210 BTC-USD",
    );
  });

  it("keeps whole units readable", () => {
    expect(describeAction({ type: "place_order", side: "sell", qty: 12, symbol: "AAPL" })).toBe(
      "sell 12.00 AAPL",
    );
  });

  it("shows what a note says rather than that a note exists", () => {
    // An agent that writes four notes should show four different things.
    expect(describeAction({ type: "write_note", note: "market closed" })).toBe("market closed");
  });

  it("truncates a long note instead of breaking the row", () => {
    const long = "a".repeat(90);
    const shown = describeAction({ type: "write_note", note: long });
    expect(shown.length).toBeLessThan(50);
    expect(shown.endsWith("…")).toBe(true);
  });

  it("falls back when a note is empty", () => {
    expect(describeAction({ type: "write_note", note: "  " })).toBe("note to self");
  });

  it("does not crash on an action it has never seen", () => {
    expect(describeAction({ type: "some_new_thing" })).toBe("some new thing");
    expect(describeAction({})).toBe("action");
  });
});

describe("suggesting a name", () => {
  it("takes the first few words of the docstring", () => {
    expect(suggestName("Volatility regime agent: buys dips when calm.")).toBe(
      "volatility-regime-agent",
    );
  });

  it("drops punctuation that cannot be in a name", () => {
    expect(suggestName("Mean-reversion (v2) — trades the spread")).not.toContain("(");
  });

  it("survives an empty summary", () => {
    expect(suggestName("")).toBe("");
  });
});
