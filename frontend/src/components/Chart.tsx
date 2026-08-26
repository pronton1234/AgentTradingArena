/**
 * SVG line charts.
 *
 * Hand-drawn rather than pulled from a charting library: the two charts this
 * project needs are a price series with trade markers and a set of overlaid
 * equity curves, and both are a path and some axes. A library would add a
 * megabyte and a styling system to fight with, and would still need custom work
 * for the markers.
 *
 * All charts share one coordinate helper so the axes, gridlines and series
 * cannot drift out of alignment — the classic failure of hand-rolled charts.
 */

import { useMemo } from "react";
import { price as fmtPrice } from "../lib/format";

export interface Series {
  key: string;
  label: string;
  color: string;
  points: { x: number; y: number }[];
  /** Drawn dashed from this x onward — used to show an agent halted mid-run. */
  dashedFrom?: number;
  width?: number;
}

export interface Marker {
  x: number;
  y: number;
  kind: "buy" | "sell" | "agent";
  title?: string;
}

interface Props {
  series: Series[];
  markers?: Marker[];
  height?: number;
  /** Force the y-axis to include this value, e.g. the starting capital. */
  includeY?: number;
  yFormat?: (v: number) => string;
  xFormat?: (v: number) => string;
  fillFirst?: boolean;
  emptyMessage?: string;
}

const PAD = { top: 12, right: 66, bottom: 22, left: 8 };

export function Chart({
  series,
  markers = [],
  height = 280,
  includeY,
  yFormat = (v) => fmtPrice(v, 0),
  xFormat,
  fillFirst = false,
  emptyMessage = "waiting for data",
}: Props) {
  const width = 1000; // viewBox units; the SVG scales to its container.

  const scale = useMemo(() => {
    const points = series.flatMap((s) => s.points);
    if (points.length === 0) return null;

    let minX = Infinity;
    let maxX = -Infinity;
    let minY = Infinity;
    let maxY = -Infinity;
    for (const p of points) {
      if (p.x < minX) minX = p.x;
      if (p.x > maxX) maxX = p.x;
      if (p.y < minY) minY = p.y;
      if (p.y > maxY) maxY = p.y;
    }
    if (includeY !== undefined) {
      minY = Math.min(minY, includeY);
      maxY = Math.max(maxY, includeY);
    }

    // A flat series has zero range, which would divide by zero and collapse the
    // line onto an edge. Give it a small band so it draws as a straight line
    // through the middle, which is what it is.
    if (maxY - minY < 1e-9) {
      const pad = Math.max(Math.abs(maxY) * 0.01, 1);
      minY -= pad;
      maxY += pad;
    }
    if (maxX - minX < 1e-9) maxX = minX + 1;

    const plotW = width - PAD.left - PAD.right;
    const plotH = height - PAD.top - PAD.bottom;
    return {
      minX,
      maxX,
      minY,
      maxY,
      x: (v: number) => PAD.left + ((v - minX) / (maxX - minX)) * plotW,
      y: (v: number) => PAD.top + (1 - (v - minY) / (maxY - minY)) * plotH,
    };
  }, [series, height, includeY]);

  if (!scale) {
    return (
      <div
        style={{
          height,
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          color: "var(--ink-faint)",
          fontSize: 12,
        }}
      >
        {emptyMessage}
      </div>
    );
  }

  const ticks = [0, 0.25, 0.5, 0.75, 1].map((t) => scale.minY + t * (scale.maxY - scale.minY));

  const path = (points: { x: number; y: number }[]) =>
    points.map((p, i) => `${i === 0 ? "M" : "L"}${scale.x(p.x).toFixed(2)},${scale.y(p.y).toFixed(2)}`).join(" ");

  return (
    <svg
      viewBox={`0 0 ${width} ${height}`}
      style={{ width: "100%", height, display: "block", overflow: "visible" }}
      role="img"
      aria-label={series.map((s) => s.label).join(", ")}
    >
      <defs>
        <linearGradient id="chart-fade" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={series[0]?.color ?? "var(--amber)"} stopOpacity="0.16" />
          <stop offset="100%" stopColor={series[0]?.color ?? "var(--amber)"} stopOpacity="0" />
        </linearGradient>
      </defs>

      {ticks.map((value) => (
        <g key={value}>
          <line
            x1={PAD.left}
            y1={scale.y(value)}
            x2={width - PAD.right}
            y2={scale.y(value)}
            stroke="var(--rule-faint)"
            strokeWidth={1}
          />
          <text
            x={width - PAD.right + 8}
            y={scale.y(value) + 3.5}
            fill="var(--ink-faint)"
            fontSize={10}
            fontFamily="var(--mono)"
          >
            {yFormat(value)}
          </text>
        </g>
      ))}

      {fillFirst && series[0] && series[0].points.length > 1 && (
        <path
          d={`${path(series[0].points)} L${scale.x(series[0].points[series[0].points.length - 1]!.x).toFixed(2)},${height - PAD.bottom} L${scale.x(series[0].points[0]!.x).toFixed(2)},${height - PAD.bottom} Z`}
          fill="url(#chart-fade)"
        />
      )}

      {series.map((s) => {
        if (s.points.length === 0) return null;
        if (s.dashedFrom === undefined) {
          return (
            <path
              key={s.key}
              d={path(s.points)}
              fill="none"
              stroke={s.color}
              strokeWidth={s.width ?? 1.8}
              strokeLinejoin="round"
              strokeLinecap="round"
            />
          );
        }
        // A halted agent's equity is real up to the halt and merely held flat
        // afterwards. Drawing the held part dashed says so without a legend.
        const solid = s.points.filter((p) => p.x <= s.dashedFrom!);
        const dashed = s.points.filter((p) => p.x >= s.dashedFrom!);
        return (
          <g key={s.key}>
            <path d={path(solid)} fill="none" stroke={s.color} strokeWidth={s.width ?? 1.8} strokeLinejoin="round" />
            <path
              d={path(dashed)}
              fill="none"
              stroke={s.color}
              strokeWidth={1.3}
              strokeDasharray="3 4"
              opacity={0.5}
            />
          </g>
        );
      })}

      {markers.map((m, i) => {
        const x = scale.x(m.x);
        const y = scale.y(m.y);
        if (m.kind === "agent") {
          return (
            <circle key={i} cx={x} cy={y} r={4.5} fill="none" stroke="var(--amber)" strokeWidth={1.7}>
              {m.title && <title>{m.title}</title>}
            </circle>
          );
        }
        // Buy points up from below the price, sell points down from above, so
        // the marker never sits on top of the line it refers to.
        const d =
          m.kind === "buy"
            ? `M${x} ${y + 7} L${x + 5} ${y + 16} L${x - 5} ${y + 16} Z`
            : `M${x} ${y - 7} L${x - 5} ${y - 16} L${x + 5} ${y - 16} Z`;
        return (
          <path key={i} d={d} fill={m.kind === "buy" ? "var(--green)" : "var(--red)"}>
            {m.title && <title>{m.title}</title>}
          </path>
        );
      })}

      {/* Last value, called out on the axis. */}
      {series[0] && series[0].points.length > 0 && (
        <>
          <line
            x1={PAD.left}
            y1={scale.y(series[0].points[series[0].points.length - 1]!.y)}
            x2={width - PAD.right}
            y2={scale.y(series[0].points[series[0].points.length - 1]!.y)}
            stroke={series[0].color}
            strokeWidth={1}
            strokeDasharray="3 4"
            opacity={0.45}
          />
          <rect
            x={width - PAD.right + 2}
            y={scale.y(series[0].points[series[0].points.length - 1]!.y) - 9}
            width={PAD.right - 4}
            height={18}
            fill={series[0].color}
          />
          <text
            x={width - PAD.right / 2}
            y={scale.y(series[0].points[series[0].points.length - 1]!.y) + 4}
            fill="var(--ground)"
            fontSize={10.5}
            fontWeight={600}
            textAnchor="middle"
            fontFamily="var(--mono)"
          >
            {yFormat(series[0].points[series[0].points.length - 1]!.y)}
          </text>
        </>
      )}

      {xFormat && (
        <>
          <text x={PAD.left} y={height - 4} fill="var(--ink-faint)" fontSize={10} fontFamily="var(--mono)">
            {xFormat(scale.minX)}
          </text>
          <text
            x={width - PAD.right}
            y={height - 4}
            fill="var(--ink-faint)"
            fontSize={10}
            textAnchor="end"
            fontFamily="var(--mono)"
          >
            {xFormat(scale.maxX)}
          </text>
        </>
      )}
    </svg>
  );
}
