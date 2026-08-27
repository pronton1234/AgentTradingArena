/**
 * A candle chart you can actually use.
 *
 * Scroll to zoom around the cursor, drag to pan, crosshair reads out the bar
 * under the pointer. SVG rather than canvas because at a few hundred visible
 * bars the DOM keeps up comfortably, and it stays inspectable, themeable and
 * accessible — the same reasons the rest of the charting here is hand-drawn.
 *
 * All the arithmetic lives in lib/candles.ts, which is tested. This file is
 * geometry to pixels and nothing else.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  type Candle, type Viewport,
  barAt, clampViewport, panBy, priceScale, visible, zoomAt,
} from "../lib/candles";
import { compact, quoteFormatter } from "../lib/format";

export interface TradeMarker {
  ts: number;
  price: number;
  side: "buy" | "sell";
  agentId: number;
  agentName: string;
  colour: string;
  /** Shown when the marker is clicked. */
  detail?: unknown;
}

const PAD = { top: 10, right: 68, bottom: 20, left: 8 };
/** How much of the height the volume histogram takes. */
const VOLUME_FRACTION = 0.18;

export function CandleChart({
  bars,
  height = 420,
  markers = [],
  onMarkerClick,
  loading = false,
  emptyMessage = "No bars for this window.",
  assetClass,
}: {
  bars: Candle[];
  height?: number;
  markers?: TradeMarker[];
  onMarkerClick?: (marker: TradeMarker) => void;
  loading?: boolean;
  emptyMessage?: string;
  /**
   * Decides how a number on this chart is read. An event contract is quoted in
   * dollars per contract, which is the same number as the probability — "0.21"
   * makes it look like a penny stock, "21%" says what the market believes.
   */
  assetClass?: string;
}) {
  const fmtPrice = quoteFormatter(assetClass);
  // An event contract is drawn as a probability line, the way the venue that
  // sells it draws it. Candles encode open/high/low/close, which is meaningful
  // for something with continuous two-sided flow; a thin prediction market
  // mostly has periods with no trade at all, and drawing those as bars fills
  // the chart with degenerate one-pixel candles that carry no information.
  const asLine = assetClass === "event";
  const host = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(900);
  const [view, setView] = useState<Viewport>({ start: 0, count: 120 });
  const [cursor, setCursor] = useState<{ x: number; y: number; index: number } | null>(null);
  const drag = useRef<{ x: number; start: number } | null>(null);

  // Follow the container rather than assuming a width: this sits in a panel
  // that changes size when the reasoning column collapses.
  useEffect(() => {
    if (!host.current) return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry) setWidth(Math.max(320, entry.contentRect.width));
    });
    observer.observe(host.current);
    return () => observer.disconnect();
  }, []);

  // Land on the most recent bars whenever the series changes length
  // meaningfully — a new symbol or timeframe should show 'now', not wherever
  // the previous chart happened to be scrolled to.
  const signature = `${bars.length}:${bars[0]?.ts ?? 0}`;
  const lastSignature = useRef(signature);
  useEffect(() => {
    if (lastSignature.current === signature) return;
    lastSignature.current = signature;
    const count = Math.min(bars.length, 140);
    setView({ start: Math.max(0, bars.length - count), count: Math.max(count, 1) });
  }, [signature, bars.length]);

  const clamped = clampViewport(view, bars.length);
  const shown = useMemo(() => visible(bars, clamped), [bars, clamped.start, clamped.count]);
  const scale = useMemo(() => priceScale(shown), [shown]);

  const plotHeight = height - PAD.top - PAD.bottom;
  const priceHeight = plotHeight * (1 - VOLUME_FRACTION);
  const volumeTop = PAD.top + priceHeight + 6;
  const volumeHeight = plotHeight * VOLUME_FRACTION - 6;
  const plotWidth = width - PAD.left - PAD.right;

  const slot = shown.length > 0 ? plotWidth / shown.length : plotWidth;
  const bodyWidth = Math.max(1, Math.min(slot * 0.7, 18));

  const xOf = (i: number) => PAD.left + (i + 0.5) * slot;
  const yOf = (p: number) =>
    PAD.top + priceHeight - ((p - scale.min) / (scale.max - scale.min || 1)) * priceHeight;

  const maxVolume = useMemo(() => Math.max(...shown.map((b) => b.v), 1), [shown]);

  // --- interaction ---------------------------------------------------------

  const onWheel = useCallback(
    (e: React.WheelEvent) => {
      if (bars.length === 0) return;
      e.preventDefault();
      const rect = e.currentTarget.getBoundingClientRect();
      const fraction = Math.max(0, Math.min(1, (e.clientX - rect.left - PAD.left) / plotWidth));
      // Trackpads report far smaller deltas than a wheel; normalising by sign
      // keeps both feeling the same.
      const factor = e.deltaY > 0 ? 1.15 : 1 / 1.15;
      setView((v) => zoomAt(v, bars.length, factor, fraction));
    },
    [bars.length, plotWidth],
  );

  const onPointerDown = (e: React.PointerEvent) => {
    if (bars.length === 0) return;
    (e.target as Element).setPointerCapture?.(e.pointerId);
    drag.current = { x: e.clientX, start: clamped.start };
  };

  const onPointerMove = (e: React.PointerEvent) => {
    const rect = e.currentTarget.getBoundingClientRect();

    if (drag.current) {
      const movedPixels = e.clientX - drag.current.x;
      const movedBars = Math.round(-movedPixels / Math.max(slot, 0.5));
      setView((v) => panBy({ start: drag.current!.start, count: v.count }, bars.length, movedBars));
      return;
    }

    const fraction = Math.max(0, Math.min(1, (e.clientX - rect.left - PAD.left) / plotWidth));
    const index = barAt(clamped, bars.length, fraction);
    setCursor({ x: e.clientX - rect.left, y: e.clientY - rect.top, index });
  };

  const endDrag = (e: React.PointerEvent) => {
    (e.target as Element).releasePointerCapture?.(e.pointerId);
    drag.current = null;
  };

  const hovered = cursor && cursor.index >= 0 ? bars[cursor.index] : undefined;
  const hoveredIndex = cursor ? cursor.index : -1;

  // Markers are placed by timestamp, so a trade lands on the bar it happened
  // in rather than on whichever bar shares its index.
  const placedMarkers = useMemo(() => {
    if (shown.length === 0) return [];
    const first = shown[0]!.ts;
    const last = shown[shown.length - 1]!.ts;
    const span = last - first || 1;
    return markers
      .filter((m) => m.ts >= first && m.ts <= last)
      .map((m) => ({
        marker: m,
        x: PAD.left + ((m.ts - first) / span) * (plotWidth - slot) + slot / 2,
        y: yOf(m.price),
      }));
  }, [markers, shown, plotWidth, slot, scale.min, scale.max]);

  if (bars.length === 0) {
    return (
      <div
        ref={host}
        style={{
          height,
          display: "grid",
          placeItems: "center",
          color: "var(--ink-faint)",
          fontSize: 12.5,
        }}
      >
        {loading ? "Loading bars…" : emptyMessage}
      </div>
    );
  }

  return (
    <div ref={host} style={{ position: "relative", userSelect: "none" }}>
      <svg
        width="100%"
        height={height}
        viewBox={`0 0 ${width} ${height}`}
        onWheel={onWheel}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={endDrag}
        onPointerCancel={endDrag}
        onPointerLeave={(e) => {
          endDrag(e);
          setCursor(null);
        }}
        style={{ display: "block", cursor: drag.current ? "grabbing" : "crosshair", touchAction: "none" }}
        role="img"
        aria-label={`Price chart, ${shown.length} bars`}
      >
        {/* gridlines and the price axis */}
        {scale.ticks.map((t) => (
          <g key={t}>
            <line
              x1={PAD.left} x2={width - PAD.right} y1={yOf(t)} y2={yOf(t)}
              stroke="var(--grid)" strokeWidth={1}
            />
            <text
              x={width - PAD.right + 6} y={yOf(t)} dominantBaseline="central"
              fontFamily="var(--mono)" fontSize={10} fill="var(--ink-faint)"
            >
              {fmtPrice(t, tickDecimals(scale.ticks))}
            </text>
          </g>
        ))}

        {/* volume — the hovered bar brightens along with its candle, so the
            crosshair reads as one thing rather than two */}
        {shown.map((b, i) => {
          const h = Math.max(1, (b.v / maxVolume) * volumeHeight);
          const hot = hoveredIndex === clamped.start + i;
          return (
            <rect
              key={`v${b.ts}`}
              x={xOf(i) - bodyWidth / 2}
              y={volumeTop + volumeHeight - h}
              width={bodyWidth}
              height={h}
              fill={b.c >= b.o ? "var(--volume-up)" : "var(--volume-down)"}
              opacity={hoveredIndex < 0 || hot ? 1 : 0.55}
              stroke={hot ? (b.c >= b.o ? "var(--green)" : "var(--red)") : "none"}
              strokeWidth={hot ? 1 : 0}
            />
          );
        })}

        {/* the price itself: a line for a probability, candles for a price */}
        {asLine ? (
          <ProbabilityLine
            bars={shown}
            xOf={xOf}
            yOf={yOf}
            baseline={PAD.top + priceHeight}
            hoveredIndex={hoveredIndex - clamped.start}
          />
        ) : (
          shown.map((b, i) => {
            const up = b.c >= b.o;
            const colour = up ? "var(--candle-up)" : "var(--candle-down)";
            const x = xOf(i);
            const top = yOf(Math.max(b.o, b.c));
            const bottom = yOf(Math.min(b.o, b.c));
            const hot = hoveredIndex === clamped.start + i;
            return (
              <g key={b.ts} opacity={hoveredIndex < 0 || hot ? 1 : 0.55}>
                <line
                  x1={x} x2={x} y1={yOf(b.h)} y2={yOf(b.l)}
                  stroke={colour} strokeWidth={hot ? 1.75 : 1}
                />
                <rect
                  x={x - bodyWidth / 2}
                  y={top}
                  width={bodyWidth}
                  // A doji has zero body height and would vanish entirely.
                  height={Math.max(1, bottom - top)}
                  fill={colour}
                  stroke={hot ? "var(--ink)" : "none"}
                  strokeWidth={hot ? 0.75 : 0}
                />
              </g>
            );
          })
        )}

        {/* agent trades */}
        {placedMarkers.map(({ marker, x, y }, i) => (
          <g
            key={`m${i}`}
            onClick={() => onMarkerClick?.(marker)}
            style={{ cursor: onMarkerClick ? "pointer" : "default" }}
          >
            <circle cx={x} cy={y} r={7} fill="transparent" />
            <path
              d={marker.side === "buy"
                ? `M ${x} ${y - 5} L ${x + 4.5} ${y + 3} L ${x - 4.5} ${y + 3} Z`
                : `M ${x} ${y + 5} L ${x + 4.5} ${y - 3} L ${x - 4.5} ${y - 3} Z`}
              fill={marker.colour}
              stroke="var(--ground)"
              strokeWidth={0.75}
            />
          </g>
        ))}

        {/* crosshair */}
        {cursor && hovered && (
          <g pointerEvents="none">
            <line
              x1={cursor.x} x2={cursor.x} y1={PAD.top} y2={PAD.top + plotHeight}
              stroke="var(--crosshair)" strokeWidth={1} strokeDasharray="3 3"
            />
            <line
              x1={PAD.left} x2={width - PAD.right} y1={cursor.y} y2={cursor.y}
              stroke="var(--crosshair)" strokeWidth={1} strokeDasharray="3 3"
            />
            <rect
              x={width - PAD.right + 2}
              y={cursor.y - 8}
              width={PAD.right - 4}
              height={16}
              fill="var(--amber)"
              rx={2}
            />
            <text
              x={width - PAD.right + 6} y={cursor.y} dominantBaseline="central"
              fontFamily="var(--mono)" fontSize={10} fill="var(--ground)"
            >
              {fmtPrice(priceAt(cursor.y, scale, PAD.top, priceHeight), tickDecimals(scale.ticks))}
            </text>
          </g>
        )}
      </svg>

      {cursor && hovered && <Readout bar={hovered} x={cursor.x} width={width} format={fmtPrice} single={asLine} />}
    </div>
  );
}

/** The OHLCV strip that follows the crosshair. */
function Readout({
  bar,
  x,
  width,
  format,
  single,
}: {
  bar: Candle;
  x: number;
  width: number;
  /** The same formatter the axis uses, so the two agree. */
  format: (v: number, d?: number) => string;
  /**
   * One number instead of four. A line chart plots the close and nothing else,
   * so quoting an open, high and low next to it would describe a shape that is
   * not on the screen.
   */
  single?: boolean;
}) {
  const up = bar.c >= bar.o;
  const decimals = bar.c < 10 ? 4 : bar.c < 1000 ? 2 : 2;
  // Flips to the other side near the right edge so it never runs off.
  const left = x > width - 260 ? Math.max(8, x - 250) : x + 14;

  return (
    <div
      style={{
        position: "absolute",
        left,
        top: 6,
        pointerEvents: "none",
        background: "var(--ground-float)",
        border: "1px solid var(--rule)",
        borderRadius: 4,
        padding: "6px 9px",
        fontFamily: "var(--mono)",
        fontSize: 10.5,
        lineHeight: 1.6,
        color: "var(--ink-muted)",
        whiteSpace: "nowrap",
        boxShadow: "0 4px 14px rgba(0,0,0,0.45)",
      }}
    >
      <div style={{ color: "var(--ink-dim)", marginBottom: 2 }}>
        {new Date(bar.ts / 1e6).toLocaleString(undefined, {
          month: "short", day: "numeric", hour: "2-digit", minute: "2-digit",
        })}
      </div>
      {single ? (
        <span style={{ color: up ? "var(--green)" : "var(--red)", fontSize: 12 }}>
          {format(bar.c, decimals)}
        </span>
      ) : (
        <>
          <span style={{ color: "var(--ink-faint)" }}>O</span> {format(bar.o, decimals)}{"  "}
          <span style={{ color: "var(--ink-faint)" }}>H</span> {format(bar.h, decimals)}{"  "}
          <span style={{ color: "var(--ink-faint)" }}>L</span> {format(bar.l, decimals)}{"  "}
          <span style={{ color: "var(--ink-faint)" }}>C</span>{" "}
          <span style={{ color: up ? "var(--green)" : "var(--red)" }}>{format(bar.c, decimals)}</span>
        </>
      )}
      {bar.v > 0 && (
        <>
          {"  "}
          <span style={{ color: "var(--ink-faint)" }}>V</span> {compact(bar.v)}
        </>
      )}
    </div>
  );
}

function priceAt(y: number, scale: { min: number; max: number }, top: number, h: number): number {
  return scale.max - ((y - top) / h) * (scale.max - scale.min);
}

/**
 * A prediction market's probability over time.
 *
 * One line and an area under it, which is how the venue selling these draws
 * them — and the right shape for the data. Most periods in a thin contract have
 * no trade, so the honest bar for them is flat; a chart of flat bars is a chart
 * of nothing. A line says "the market thought 21% here and 19% there" without
 * pretending each period had a range it did not.
 *
 * Green or red by where it ended against where it started, matching the change
 * figure in the header.
 */
function ProbabilityLine({
  bars,
  xOf,
  yOf,
  baseline,
  hoveredIndex,
}: {
  bars: Candle[];
  xOf: (i: number) => number;
  yOf: (p: number) => number;
  /** The bottom of the price plot, where the area fill closes. */
  baseline: number;
  hoveredIndex: number;
}) {
  if (bars.length === 0) return null;

  const points = bars.map((b, i) => `${xOf(i).toFixed(2)},${yOf(b.c).toFixed(2)}`);
  const line = `M ${points.join(" L ")}`;
  const area =
    `${line} L ${xOf(bars.length - 1).toFixed(2)},${baseline.toFixed(2)}` +
    ` L ${xOf(0).toFixed(2)},${baseline.toFixed(2)} Z`;

  const up = bars[bars.length - 1]!.c >= bars[0]!.c;
  const colour = up ? "var(--green)" : "var(--red)";
  const wash = up ? "var(--green)" : "var(--red)";
  const gradient = up ? "prob-up" : "prob-down";

  const hot = hoveredIndex >= 0 && hoveredIndex < bars.length ? bars[hoveredIndex] : undefined;

  return (
    <g>
      <defs>
        <linearGradient id={gradient} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={wash} stopOpacity={0.28} />
          <stop offset="100%" stopColor={wash} stopOpacity={0} />
        </linearGradient>
      </defs>
      <path d={area} fill={`url(#${gradient})`} />
      <path
        d={line}
        fill="none"
        stroke={colour}
        strokeWidth={1.6}
        strokeLinejoin="round"
        strokeLinecap="round"
      />
      {hot && (
        // The crosshair already marks the moment; this marks the value, so the
        // number in the readout has something to point at.
        <circle
          cx={xOf(hoveredIndex)}
          cy={yOf(hot.c)}
          r={3.2}
          fill="var(--ground)"
          stroke={colour}
          strokeWidth={1.8}
        />
      )}
    </g>
  );
}

/** Enough decimals to tell two gridlines apart, and no more. */
function tickDecimals(ticks: number[]): number {
  if (ticks.length < 2) return 2;
  const step = Math.abs(ticks[1]! - ticks[0]!);
  if (step >= 100) return 0;
  if (step >= 1) return 2;
  if (step >= 0.01) return 4;
  return 6;
}


