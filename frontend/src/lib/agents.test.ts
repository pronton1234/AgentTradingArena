import { describe, expect, it } from "vitest";
import { identityFor, shortModel, STRATEGIES } from "./agents";

describe("agent identity", () => {
  it("describes every strategy in plain language", () => {
    for (const strategy of [...STRATEGIES, "baseline"]) {
      const identity = identityFor(strategy);
      expect(identity.tagline.length, `${strategy} has no tagline`).toBeGreaterThan(10);
      expect(identity.initials).toHaveLength(2);
      expect(identity.risk.length).toBeGreaterThan(10);
    }
  });

  it("avoids jargon in the taglines", () => {
    // These are the first words a visitor reads about each agent.
    for (const strategy of STRATEGIES) {
      const tagline = identityFor(strategy).tagline.toLowerCase();
      for (const jargon of ["sigma", "z-score", "mean reversion", "alpha", "basis point", "kelly"]) {
        expect(tagline, `${strategy}: "${tagline}"`).not.toContain(jargon);
      }
    }
  });

  it("gives each strategy a distinct colour so a line means one thing everywhere", () => {
    const colors = STRATEGIES.map((s) => identityFor(s).color);
    expect(new Set(colors).size).toBe(colors.length);
  });

  it("falls back rather than throwing on a submitted strategy it has never seen", () => {
    const unknown = identityFor("someone-elses-strategy");
    expect(unknown.tagline).toBeTruthy();
    expect(unknown.color).toBeTruthy();
  });

  it("shortens model names to something readable", () => {
    expect(shortModel("claude-haiku-4-5-20251001")).toBe("haiku 4.5");
    expect(shortModel("claude-opus-5")).toBe("opus 5");
    expect(shortModel(undefined)).toBe("");
  });
});
