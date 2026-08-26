/**
 * A tiny equity trend, drawn inline.
 *
 * A leaderboard row says an agent is up 4.8%; a sparkline says whether it got
 * there steadily or survived a 20% hole on the way. That shape is most of what
 * a reader wants and none of it fits in a number.
 */

interface Props {
  values: number[];
  color: string;
  /** Draws a dotted line at this value — the starting capital. */
  baseline?: number;
  width?: number;
  height?: number;
}

export function Sparkline({ values, color, baseline, width = 92, height = 26 }: Props) {
  if (values.length < 2) {
    return <div style={{ width, height }} aria-hidden="true" />;
  }

  let min = Math.min(...values);
  let max = Math.max(...values);
  if (baseline !== undefined) {
    min = Math.min(min, baseline);
    max = Math.max(max, baseline);
  }
  // A perfectly flat series has no range to scale into; give it a band so it
  // draws as the straight line it is rather than collapsing onto an edge.
  if (max - min < 1e-9) {
    const pad = Math.max(Math.abs(max) * 0.001, 1);
    min -= pad;
    max += pad;
  }

  const x = (i: number) => (i / (values.length - 1)) * width;
  const y = (v: number) => height - ((v - min) / (max - min)) * height;

  const path = values.map((v, i) => `${i === 0 ? "M" : "L"}${x(i).toFixed(1)},${y(v).toFixed(1)}`).join(" ");
  const last = values[values.length - 1]!;

  return (
    <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} aria-hidden="true" style={{ display: "block", overflow: "visible" }}>
      {baseline !== undefined && (
        <line
          x1={0}
          y1={y(baseline)}
          x2={width}
          y2={y(baseline)}
          stroke="var(--ink-faint)"
          strokeWidth={1}
          strokeDasharray="2 3"
          opacity={0.6}
        />
      )}
      <path d={path} fill="none" stroke={color} strokeWidth={1.5} strokeLinejoin="round" strokeLinecap="round" />
      <circle cx={x(values.length - 1)} cy={y(last)} r={2.2} fill={color} />
    </svg>
  );
}
