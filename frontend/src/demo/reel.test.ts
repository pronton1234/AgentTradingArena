/**
 * The demo reel is the first thing a visitor sees, and it is generated from a
 * real run by scripts/make_demo_reel.py. These check that what ships is
 * coherent — a landing page quietly showing a broken or dishonest reel is worse
 * than one showing nothing.
 */

import { describe, expect, it } from "vitest";
import { REEL } from "./useReel";

describe("demo reel", () => {
  it("is labelled a recording", () => {
    // Showing a replay is fine. Letting someone believe it is live is not.
    expect(REEL.recorded).toBe(true);
  });

  it("has a frame count that plays in a sensible loop", () => {
    expect(REEL.timeline.length).toBeGreaterThan(40);
    expect(REEL.timeline.length).toBeLessThan(200);
  });

  it("keeps every series the same length as the timeline", () => {
    // A short series would render as a line that stops mid-chart.
    for (const agent of REEL.agents) {
      expect(agent.equity, agent.name).toHaveLength(REEL.timeline.length);
    }
    expect(REEL.baseline.equity).toHaveLength(REEL.timeline.length);
  });

  it("runs in chronological order", () => {
    for (let i = 1; i < REEL.timeline.length; i++) {
      expect(REEL.timeline[i]).toBeGreaterThan(REEL.timeline[i - 1]!);
    }
  });

  it("ends where the headline numbers say it ends", () => {
    // The reel's last frame and the quoted return come from the same run; if
    // they disagree, one of them is lying to the visitor.
    for (const agent of REEL.agents) {
      const finalFromCurve = agent.equity[agent.equity.length - 1]! / REEL.starting_cash - 1;
      expect(Math.abs(finalFromCurve - agent.final_return), agent.name).toBeLessThan(0.02);
    }
    const baselineFinal = REEL.baseline.equity[REEL.baseline.equity.length - 1]! / REEL.starting_cash - 1;
    expect(Math.abs(baselineFinal - REEL.baseline.final_return)).toBeLessThan(0.02);
  });

  it("carries reasoning worth showing", () => {
    for (const agent of REEL.agents) {
      expect(agent.reasoning.length, `${agent.name} has no reasoning`).toBeGreaterThan(3);
      for (const entry of agent.reasoning) {
        expect(entry.thesis).toBeTruthy();
        expect(entry.ts).toBeGreaterThan(0);
      }
    }
  });

  it("stays small enough to ship to a landing page", () => {
    // The full result it came from is ~3MB. This is the whole reason the
    // generator exists.
    const bytes = new TextEncoder().encode(JSON.stringify(REEL)).length;
    expect(bytes).toBeLessThan(120_000);
  });

  it("includes the market maker being stopped, because that is the interesting part", () => {
    expect(REEL.agents.some((a) => a.halted)).toBe(true);
  });
});
