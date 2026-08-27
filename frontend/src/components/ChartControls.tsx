/**
 * Timeframe and range.
 *
 * Two rows because they answer two questions — how wide is a bar, and how much
 * history — and conflating them into one set of buttons is how charts end up
 * offering "1 year of 1-minute bars", which no free provider will serve.
 *
 * A resolution the data cannot support is disabled with the reason on it,
 * rather than hidden. Hiding it makes the chart look arbitrary; saying "stocks
 * only go back 7 days at this resolution" teaches somebody something.
 */

import type { CandleInterval, Reach } from "../api/types";

export const INTERVALS: { key: CandleInterval; label: string }[] = [
  { key: "1m", label: "1m" },
  { key: "5m", label: "5m" },
  { key: "15m", label: "15m" },
  { key: "1h", label: "1h" },
  { key: "1d", label: "1D" },
];

export const RANGES: { key: string; label: string; days: number }[] = [
  { key: "1d", label: "1D", days: 1 },
  { key: "5d", label: "1W", days: 5 },
  { key: "1mo", label: "1M", days: 30 },
  { key: "6mo", label: "6M", days: 180 },
  { key: "1y", label: "1Y", days: 365 },
  { key: "5y", label: "5Y", days: 1825 },
];

/** Bars this range would need at this interval. Used to keep the two sensible. */
function barsFor(rangeDays: number, interval: CandleInterval): number {
  const perDay: Record<CandleInterval, number> = {
    "1m": 1440, "5m": 288, "15m": 96, "1h": 24, "6h": 4, "1d": 1,
  };
  return rangeDays * perDay[interval];
}

export function ChartControls({
  interval,
  range,
  available,
  onInterval,
  onRange,
}: {
  interval: CandleInterval;
  range: string;
  available: Reach[];
  onInterval: (i: CandleInterval) => void;
  onRange: (r: string) => void;
}) {
  const reachFor = (i: CandleInterval) => available.find((a) => a.interval === i);
  const rangeDays = RANGES.find((r) => r.key === range)?.days ?? 30;

  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 16,
        padding: "7px 14px",
        borderBottom: "1px solid var(--rule-soft)",
        flexWrap: "wrap",
      }}
    >
      <Group label="bar">
        {INTERVALS.map(({ key, label }) => {
          const reach = reachFor(key);
          const supported = reach !== undefined;
          const tooShallow = supported && reach.max_days > 0 && rangeDays > reach.max_days;
          // Beyond about 5000 bars the answer is a wider bar, not more points.
          const tooMany = barsFor(rangeDays, key) > 5000 * 3;
          const disabled = !supported || tooMany;

          return (
            <Pill
              key={key}
              active={interval === key}
              disabled={disabled}
              title={
                !supported
                  ? "Not available for this market"
                  : tooMany
                    ? "Too many bars for this range — pick a shorter range"
                    : tooShallow
                      ? `Only ${reach.max_days} days of history at this resolution`
                      : undefined
              }
              onClick={() => onInterval(key)}
            >
              {label}
              {tooShallow && !disabled && <Dot />}
            </Pill>
          );
        })}
      </Group>

      <Group label="range">
        {RANGES.map(({ key, label }) => (
          <Pill key={key} active={range === key} onClick={() => onRange(key)}>
            {label}
          </Pill>
        ))}
      </Group>
    </div>
  );
}

function Group({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 5 }}>
      <span className="label" style={{ color: "var(--ink-faint)", fontSize: 9.5 }}>
        {label}
      </span>
      <div style={{ display: "flex", gap: 1 }}>{children}</div>
    </div>
  );
}

function Pill({
  active,
  disabled,
  title,
  onClick,
  children,
}: {
  active: boolean;
  disabled?: boolean;
  title?: string;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      onClick={onClick}
      disabled={disabled}
      title={title}
      style={{
        fontSize: 11,
        padding: "3px 9px",
        borderRadius: 3,
        fontFamily: "var(--mono)",
        color: disabled ? "var(--ink-faint)" : active ? "var(--ground)" : "var(--ink-dim)",
        background: active ? "var(--amber)" : "transparent",
        opacity: disabled ? 0.4 : 1,
        cursor: disabled ? "not-allowed" : "pointer",
      }}
    >
      {children}
    </button>
  );
}

/** Marks a resolution whose history is shallower than the chosen range. */
function Dot() {
  return (
    <span
      title="History at this resolution is shorter than the range you picked"
      style={{
        display: "inline-block",
        width: 3,
        height: 3,
        borderRadius: "50%",
        background: "currentColor",
        verticalAlign: "super",
        marginLeft: 3,
        opacity: 0.7,
      }}
    />
  );
}
