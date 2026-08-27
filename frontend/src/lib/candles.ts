/**
 * The arithmetic behind the candle chart.
 *
 * Kept away from the drawing code because this is the part that can be wrong
 * in ways nobody notices: an off-by-one in the visible window, a price scale
 * that clips a wick, a zoom that drifts away from the cursor. All of it is
 * pure functions over numbers, so all of it can be tested.
 */

export interface Candle {
  ts: number;
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
}

export interface Viewport {
  /** Index of the first visible bar. */
  start: number;
  /** How many bars are visible. */
  count: number;
}

/** Never show fewer than this — a chart of four candles is not a chart. */
export const MIN_VISIBLE = 15;

export function clampViewport(view: Viewport, total: number): Viewport {
  if (total <= 0) return { start: 0, count: 0 };

  const count = Math.max(MIN_VISIBLE, Math.min(Math.round(view.count), total));
  // Clamped to the data rather than allowing empty space at either end: a
  // chart you can scroll off the edge of feels broken even when it is not.
  const start = Math.max(0, Math.min(Math.round(view.start), total - count));
  return { start, count };
}

export function visible(bars: Candle[], view: Viewport): Candle[] {
  const v = clampViewport(view, bars.length);
  return bars.slice(v.start, v.start + v.count);
}

export interface PriceScale {
  min: number;
  max: number;
  /** Round numbers to draw gridlines at. */
  ticks: number[];
}

/**
 * The vertical scale for a set of bars.
 *
 * Built from highs and lows, not closes: a wick that pokes outside the frame
 * is the one drawing error people do notice, and it makes the chart look like
 * it is hiding something.
 */
export function priceScale(bars: Candle[], tickCount = 5): PriceScale {
  if (bars.length === 0) return { min: 0, max: 1, ticks: [0, 1] };

  let min = Infinity;
  let max = -Infinity;
  for (const b of bars) {
    if (b.l < min) min = b.l;
    if (b.h > max) max = b.h;
  }
  if (!Number.isFinite(min) || !Number.isFinite(max)) return { min: 0, max: 1, ticks: [0, 1] };

  if (min === max) {
    // A flat series still needs a scale with height, or every bar lands on one
    // line and the chart looks broken.
    const pad = Math.abs(min) * 0.001 || 1;
    min -= pad;
    max += pad;
  } else {
    // Breathing room, so the extremes are not flush against the frame.
    const pad = (max - min) * 0.06;
    min -= pad;
    max += pad;
  }

  return { min, max, ticks: niceTicks(min, max, tickCount) };
}

/**
 * Gridline values a person would choose.
 *
 * Steps of 1, 2, 2.5 or 5 times a power of ten. Without this the labels come
 * out as 78,713.42 / 78,741.87, which nobody can read at a glance.
 */
export function niceTicks(min: number, max: number, count: number): number[] {
  if (!(max > min) || count < 2) return [min, max];

  const roughStep = (max - min) / (count - 1);
  const magnitude = Math.pow(10, Math.floor(Math.log10(roughStep)));
  const normalised = roughStep / magnitude;

  let step: number;
  if (normalised <= 1) step = magnitude;
  else if (normalised <= 2) step = 2 * magnitude;
  else if (normalised <= 2.5) step = 2.5 * magnitude;
  else if (normalised <= 5) step = 5 * magnitude;
  else step = 10 * magnitude;

  const ticks: number[] = [];
  for (let t = Math.ceil(min / step) * step; t <= max + step * 0.001; t += step) {
    ticks.push(Number(t.toFixed(10)));
  }
  return ticks.length >= 2 ? ticks : [min, max];
}

/**
 * Zoom around a fixed point.
 *
 * The bar under the cursor stays under the cursor. Zooming around the centre
 * instead is the difference between a chart that feels direct and one that
 * feels like it is fighting you.
 */
export function zoomAt(view: Viewport, total: number, factor: number, anchorFraction: number): Viewport {
  const current = clampViewport(view, total);
  const anchor = current.start + anchorFraction * current.count;

  const count = Math.max(MIN_VISIBLE, Math.min(total, Math.round(current.count * factor)));
  const start = Math.round(anchor - anchorFraction * count);
  return clampViewport({ start, count }, total);
}

/** Pan by a number of bars. */
export function panBy(view: Viewport, total: number, bars: number): Viewport {
  return clampViewport({ start: view.start + bars, count: view.count }, total);
}

/** Whether the viewport is showing the most recent bar. */
export function atLiveEdge(view: Viewport, total: number): boolean {
  const v = clampViewport(view, total);
  return v.start + v.count >= total;
}

/**
 * The bar nearest an x position, for the crosshair.
 *
 * Nearest rather than the one strictly under the pointer: at three pixels a
 * bar, requiring a hit inside the candle makes the readout flicker as the
 * cursor moves between them.
 */
export function barAt(view: Viewport, total: number, fraction: number): number {
  const v = clampViewport(view, total);
  if (v.count === 0) return -1;
  const index = v.start + Math.round(fraction * (v.count - 1));
  return Math.max(0, Math.min(total - 1, index));
}

/** How much the last bar has moved, as a fraction. */
export function changeOver(bars: Candle[]): number {
  if (bars.length < 2) return 0;
  const first = bars[0]!.o || bars[0]!.c;
  const last = bars[bars.length - 1]!.c;
  return first ? last / first - 1 : 0;
}

/**
 * Merge a live price into the forming bar.
 *
 * The last bar from the API closed at whatever the provider had when it
 * answered. A live tick after that belongs in the same bar — extending its
 * high or low and moving its close — rather than appearing as a new one, which
 * would put a one-second candle next to a one-hour candle.
 */
export function applyLivePrice(bars: Candle[], price: number, intervalMs: number, now: number): Candle[] {
  if (bars.length === 0 || !Number.isFinite(price) || price <= 0) return bars;

  const last = bars[bars.length - 1]!;
  const lastStart = last.ts / 1e6;

  if (now - lastStart < intervalMs) {
    const merged: Candle = {
      ...last,
      h: Math.max(last.h, price),
      l: Math.min(last.l, price),
      c: price,
    };
    return [...bars.slice(0, -1), merged];
  }

  // The forming bar has rolled over. Open a new one at the live price rather
  // than waiting for the next fetch, so the chart does not appear to freeze.
  const start = Math.floor(now / intervalMs) * intervalMs;
  return [...bars, { ts: start * 1e6, o: price, h: price, l: price, c: price, v: 0 }];
}
