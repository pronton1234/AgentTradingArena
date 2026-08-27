import { describe, expect, it } from "vitest";
import {
  MIN_VISIBLE, applyLivePrice, atLiveEdge, barAt, changeOver,
  clampViewport, niceTicks, panBy, priceScale, visible, zoomAt,
  type Candle,
} from "./candles";

const MIN = 60_000;
const bar = (i: number, o: number, h: number, l: number, c: number, v = 1): Candle => ({
  ts: i * MIN * 1e6, o, h, l, c, v,
});
const series = (n: number): Candle[] =>
  Array.from({ length: n }, (_, i) => bar(i, 100 + i, 102 + i, 98 + i, 101 + i));

describe("the visible window", () => {
  it("cannot be scrolled off either end", () => {
    // A chart you can scroll into empty space feels broken even when it is not.
    const bars = series(100);
    expect(clampViewport({ start: -50, count: 30 }, bars.length).start).toBe(0);
    const far = clampViewport({ start: 500, count: 30 }, bars.length);
    expect(far.start + far.count).toBe(100);
  });

  it("never shrinks below a readable number of bars", () => {
    expect(clampViewport({ start: 0, count: 2 }, 100).count).toBe(MIN_VISIBLE);
  });

  it("never shows more bars than exist", () => {
    expect(clampViewport({ start: 0, count: 999 }, 40).count).toBe(40);
  });

  it("survives an empty series", () => {
    expect(clampViewport({ start: 0, count: 30 }, 0)).toEqual({ start: 0, count: 0 });
    expect(visible([], { start: 0, count: 30 })).toEqual([]);
  });
});

describe("the price scale", () => {
  it("contains every wick", () => {
    // A wick outside the frame is the one drawing error people notice, and it
    // makes the chart look like it is hiding something.
    const bars = [bar(0, 100, 150, 50, 120), bar(1, 120, 130, 90, 95)];
    const scale = priceScale(bars);
    expect(scale.min).toBeLessThanOrEqual(50);
    expect(scale.max).toBeGreaterThanOrEqual(150);
  });

  it("gives a flat series some height", () => {
    // Otherwise every bar lands on one line.
    const flat = [bar(0, 100, 100, 100, 100), bar(1, 100, 100, 100, 100)];
    const scale = priceScale(flat);
    expect(scale.max).toBeGreaterThan(scale.min);
  });

  it("handles a single bar", () => {
    const scale = priceScale([bar(0, 100, 110, 90, 105)]);
    expect(scale.min).toBeLessThanOrEqual(90);
    expect(scale.max).toBeGreaterThanOrEqual(110);
  });

  it("chooses gridlines a person would choose", () => {
    // 78,713.42 / 78,741.87 is unreadable at a glance.
    const ticks = niceTicks(78_690, 78_760, 5);
    for (const t of ticks) {
      expect(Number.isFinite(t)).toBe(true);
    }
    const step = ticks[1]! - ticks[0]!;
    const mantissa = step / Math.pow(10, Math.floor(Math.log10(step)));
    expect([1, 2, 2.5, 5, 10]).toContain(Number(mantissa.toFixed(6)));
  });

  it("does not produce a degenerate scale for equal bounds", () => {
    expect(niceTicks(5, 5, 5).length).toBeGreaterThanOrEqual(2);
  });
});

describe("zooming", () => {
  it("keeps the bar under the cursor under the cursor", () => {
    // The difference between a chart that feels direct and one that fights you.
    const total = 1000;
    const view = { start: 400, count: 200 };
    const anchorFraction = 0.25;
    const anchorBar = view.start + anchorFraction * view.count;

    const zoomed = zoomAt(view, total, 0.5, anchorFraction);
    const newAnchor = zoomed.start + anchorFraction * zoomed.count;
    expect(Math.abs(newAnchor - anchorBar)).toBeLessThanOrEqual(1);
  });

  it("zooms out as well as in", () => {
    const view = { start: 400, count: 100 };
    expect(zoomAt(view, 1000, 2, 0.5).count).toBeGreaterThan(100);
    expect(zoomAt(view, 1000, 0.5, 0.5).count).toBeLessThan(100);
  });

  it("cannot zoom past the floor or the whole series", () => {
    let view = { start: 0, count: 1000 };
    for (let i = 0; i < 40; i++) view = zoomAt(view, 1000, 0.5, 0.5);
    expect(view.count).toBe(MIN_VISIBLE);

    for (let i = 0; i < 40; i++) view = zoomAt(view, 1000, 2, 0.5);
    expect(view.count).toBe(1000);
  });
});

describe("panning", () => {
  it("moves by whole bars and stops at the edges", () => {
    expect(panBy({ start: 100, count: 50 }, 1000, 25).start).toBe(125);
    expect(panBy({ start: 10, count: 50 }, 1000, -100).start).toBe(0);
    const end = panBy({ start: 900, count: 50 }, 1000, 500);
    expect(end.start + end.count).toBe(1000);
  });

  it("knows when it is showing the newest bar", () => {
    expect(atLiveEdge({ start: 950, count: 50 }, 1000)).toBe(true);
    expect(atLiveEdge({ start: 100, count: 50 }, 1000)).toBe(false);
  });
});

describe("the crosshair", () => {
  it("finds the bar nearest the pointer", () => {
    const view = { start: 0, count: 100 };
    expect(barAt(view, 100, 0)).toBe(0);
    expect(barAt(view, 100, 1)).toBe(99);
    expect(barAt(view, 100, 0.5)).toBeGreaterThan(45);
    expect(barAt(view, 100, 0.5)).toBeLessThan(55);
  });

  it("stays inside the series however far the pointer goes", () => {
    expect(barAt({ start: 0, count: 50 }, 50, -3)).toBe(0);
    expect(barAt({ start: 0, count: 50 }, 50, 9)).toBe(49);
  });

  it("returns nothing for an empty chart", () => {
    expect(barAt({ start: 0, count: 0 }, 0, 0.5)).toBe(-1);
  });
});

describe("merging the live price", () => {
  it("extends the forming bar rather than starting a new one", () => {
    // A one-second candle beside a one-hour candle is a bug people can see.
    const bars = [bar(0, 100, 105, 95, 102)];
    const now = 30_000; // half a minute into a one-minute bar
    const merged = applyLivePrice(bars, 110, MIN, now);

    expect(merged).toHaveLength(1);
    expect(merged[0]!.c).toBe(110);
    expect(merged[0]!.h).toBe(110);
    expect(merged[0]!.o).toBe(100);
  });

  it("lowers the forming bar's low when the price falls", () => {
    const merged = applyLivePrice([bar(0, 100, 105, 95, 102)], 90, MIN, 30_000);
    expect(merged[0]!.l).toBe(90);
  });

  it("opens a new bar once the interval has rolled over", () => {
    const bars = [bar(0, 100, 105, 95, 102)];
    const merged = applyLivePrice(bars, 110, MIN, 5 * MIN);
    expect(merged).toHaveLength(2);
    expect(merged[1]!.o).toBe(110);
    expect(merged[1]!.c).toBe(110);
  });

  it("ignores a nonsense price rather than corrupting the bar", () => {
    const bars = [bar(0, 100, 105, 95, 102)];
    for (const bad of [0, -5, NaN, Infinity]) {
      expect(applyLivePrice(bars, bad, MIN, 30_000)).toEqual(bars);
    }
  });

  it("does nothing to an empty chart", () => {
    expect(applyLivePrice([], 100, MIN, 0)).toEqual([]);
  });
});

describe("change over a window", () => {
  it("measures from the first open to the last close", () => {
    expect(changeOver([bar(0, 100, 0, 0, 105), bar(1, 105, 0, 0, 110)])).toBeCloseTo(0.1, 6);
  });

  it("is zero for a single bar or none", () => {
    expect(changeOver([])).toBe(0);
    expect(changeOver([bar(0, 100, 0, 0, 110)])).toBe(0);
  });
});
