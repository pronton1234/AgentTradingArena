/**
 * The glossary has to stay aligned with the terms it explains.
 *
 * A tooltip that confidently gives the wrong definition is worse than none: the
 * reader has no way to tell. These check that every term used in the UI has a
 * definition, and that the definitions read as explanations rather than
 * restating the jargon.
 */

import { describe, expect, it } from "vitest";
import { TERMS } from "./Tooltip";

describe("glossary", () => {
  it("defines every term the interface exposes", () => {
    for (const key of [
      "return", "cagr", "maxDrawdown", "sharpe", "sortino", "winRate",
      "profitFactor", "trades", "agentVsAgent", "spread", "book",
      "equity", "exposure", "halted", "baseline", "slippage", "llm",
    ] as const) {
      expect(TERMS[key], `${key} has no definition`).toBeTruthy();
    }
  });

  it("explains rather than restating the term", () => {
    // "Sharpe: the Sharpe ratio" helps nobody.
    expect(TERMS.sharpe.toLowerCase()).toContain("volatility");
    expect(TERMS.maxDrawdown.toLowerCase()).toContain("fall");
    expect(TERMS.agentVsAgent.toLowerCase()).toContain("another");
    expect(TERMS.baseline.toLowerCase()).toContain("hold");
  });

  it("gives a sense of scale where a bare number would not", () => {
    // A figure with no scale is not information: "Sharpe 0.4" means nothing
    // unless you are told what good looks like.
    expect(TERMS.sharpe).toMatch(/above 1|above 2/i);
    expect(TERMS.profitFactor).toMatch(/above 1/i);
  });

  it("keeps definitions short enough to read in a hover", () => {
    for (const [key, text] of Object.entries(TERMS)) {
      expect(text.length, `${key} is ${text.length} chars`).toBeLessThan(230);
    }
  });
});
