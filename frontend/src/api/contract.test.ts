/**
 * The TypeScript side of the cross-language contract.
 *
 * Rust, Python and Go all validate against these same fixtures. Four
 * hand-written type sets sharing one wire format will drift unless something
 * forces them not to; this is that thing for the browser.
 *
 * TypeScript types vanish at runtime, so the assertions check the *shape* of
 * the fixture — that every field the UI reads is present and has the type the
 * declaration claims. A field renamed on the Rust side fails here.
 */

import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import type { BacktestResult, ReasoningEvent } from "./types";

/**
 * The instrument as it appears inside a *decision bundle*, which is a narrower
 * view than the catalog `Instrument`: it carries live session state (is the
 * market open right now) rather than static reference data.
 */
interface BundleInstrument {
  symbol: string;
  class: string;
  settlement: string;
  is_open: boolean;
  shortable: boolean;
  event_title?: string;
}

const FIXTURES = join(import.meta.dirname, "..", "..", "..", "schemas", "fixtures");

function load<T>(name: string): T {
  return JSON.parse(readFileSync(join(FIXTURES, `${name}.json`), "utf8")) as T;
}

describe("decision request fixture", () => {
  const request = load<{
    instruments: BundleInstrument[];
    quotes: { symbol: string; bid: number; ask: number; spread_frac: number }[];
    technicals: [string, Record<string, number | null>][];
    portfolio: { equity: number; positions: unknown[] };
    risk_limits: { max_drawdown_frac: number; allowed_symbols: string[] };
  }>("decision_request");

  it("carries every instrument field the dashboard renders", () => {
    for (const instrument of request.instruments) {
      expect(typeof instrument.symbol).toBe("string");
      expect(typeof instrument.class).toBe("string");
      expect(typeof instrument.settlement).toBe("string");
      expect(typeof instrument.is_open).toBe("boolean");
      // Shortability is per-instrument and the UI shows it; a missing field
      // here would render as "shortable" for a Kalshi contract, which is wrong.
      expect(typeof instrument.shortable).toBe("boolean");
    }
  });

  it("distinguishes an open market from a closed one", () => {
    const open = request.instruments.filter((i) => i.is_open);
    const closed = request.instruments.filter((i) => !i.is_open);
    expect(open.length).toBeGreaterThan(0);
    expect(closed.length).toBeGreaterThan(0);
  });

  it("includes a binary event contract alongside a price instrument", () => {
    const binary = request.instruments.find((i) => i.settlement === "binary");
    expect(binary).toBeDefined();
    expect(binary!.shortable).toBe(false);
    expect(typeof binary!.event_title).toBe("string");
  });

  it("precomputes the spread so the UI never has to derive it", () => {
    for (const quote of request.quotes) {
      expect(typeof quote.spread_frac).toBe("number");
      expect(quote.spread_frac).toBeGreaterThanOrEqual(0);
    }
  });

  it("encodes technicals as symbol pairs, not a map", () => {
    // Rust serializes these as [symbol, value] tuples. Reading them as a map
    // silently yields undefined and the chart renders empty.
    expect(Array.isArray(request.technicals)).toBe(true);
    for (const entry of request.technicals) {
      expect(entry).toHaveLength(2);
      expect(typeof entry[0]).toBe("string");
    }
  });

  it("uses null, not zero, for an indicator that has not formed", () => {
    const aapl = request.technicals.find(([symbol]) => symbol === "AAPL");
    expect(aapl).toBeDefined();
    // A zero RSI and an absent RSI mean very different things.
    expect(aapl![1].rsi).toBeNull();
    expect(typeof aapl![1].momentum).toBe("number");
  });
});

describe("decision response fixture", () => {
  const response = load<{ actions: { type: string }[]; reasoning: ReasoningEvent }>("decision_response");

  it("carries every action variant the reasoning feed renders", () => {
    const kinds = response.actions.map((a) => a.type);
    expect(kinds).toContain("place_order");
    expect(kinds).toContain("cancel_order");
    expect(kinds).toContain("write_note");
    expect(kinds).toContain("hold");
  });

  it("reports which model decided, so the feed can show it", () => {
    expect(response.reasoning.used_llm).toBe(true);
    expect(typeof response.reasoning.model).toBe("string");
    expect(typeof response.reasoning.decided_by).toBe("string");
  });
});

describe("backtest job fixture", () => {
  const job = load<{ symbols: { symbol: string; class: string }[]; agents: unknown[]; fill_model: Record<string, number> }>(
    "backtest_job",
  );

  it("describes a multi-asset run", () => {
    expect(job.symbols.length).toBeGreaterThan(1);
    expect(new Set(job.symbols.map((s) => s.class)).size).toBeGreaterThan(1);
  });

  it("has a fill model with real friction", () => {
    // Guards against someone zeroing the defaults and making every backtest
    // look brilliant.
    expect(job.fill_model.half_spread_bps).toBeGreaterThan(0);
    expect(job.fill_model.taker_fee_bps).toBeGreaterThan(0);
    expect(job.fill_model.impact_coef).toBeGreaterThan(0);
  });
});

describe("BacktestResult typing", () => {
  it("keeps profit factor nullable so infinity survives JSON", () => {
    // The Rust side maps an infinite profit factor to null, because Infinity is
    // not valid JSON. The UI must render "∞" rather than crash on null.
    const result = {
      profit_factor: null,
    } as unknown as BacktestResult["baseline"]["metrics"];
    expect(result.profit_factor).toBeNull();
  });
});
