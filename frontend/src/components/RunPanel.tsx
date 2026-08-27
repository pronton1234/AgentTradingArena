/**
 * Running agents on whatever you are looking at.
 *
 * The point of the terminal: pick a market, pick who trades it, pick when, and
 * watch what they do. Before this the live page showed three fixed agents
 * trading four fixed instruments in the present tense, and there was nothing to
 * do but read it.
 *
 * "When" reaches as far back as the data does, which is the interesting part —
 * running the momentum agent through the 2022 crypto drawdown says more about
 * it than a quiet afternoon ever will.
 */

import { useState } from "react";
import { STRATEGIES, identityFor } from "../lib/agents";

export interface RunConfig {
  strategies: string[];
  from: string;
  to: string;
  interval: string;
  /** The chart range that shows this window, so the trades are visible. */
  chartRange: string;
}

/** Windows worth offering, as offsets from today. */
const WINDOWS: {
  key: string; label: string; years: number; months?: number; chartRange: string;
}[] = [
  { key: "1m", label: "Past month", years: 0, months: 1, chartRange: "1mo" },
  { key: "6m", label: "Past 6 months", years: 0, months: 6, chartRange: "6mo" },
  { key: "1y", label: "Past year", years: 1, chartRange: "1y" },
  { key: "2y", label: "Past 2 years", years: 2, chartRange: "5y" },
  { key: "3y", label: "Past 3 years", years: 3, chartRange: "5y" },
  { key: "5y", label: "Past 5 years", years: 5, chartRange: "5y" },
];

export function RunPanel({
  symbol,
  chartable,
  running,
  onRun,
  onClear,
  hasResult,
}: {
  symbol: string;
  chartable: boolean;
  running: boolean;
  onRun: (config: RunConfig) => void;
  onClear: () => void;
  hasResult: boolean;
}) {
  const [chosen, setChosen] = useState<string[]>(["momentum", "contrarian"]);
  const [window, setWindow] = useState("1y");

  const toggle = (strategy: string) =>
    setChosen((prev) =>
      prev.includes(strategy) ? prev.filter((s) => s !== strategy) : [...prev, strategy],
    );

  const run = () => {
    const spec = WINDOWS.find((w) => w.key === window) ?? WINDOWS[2]!;
    const to = new Date();
    const from = new Date();
    if (spec.months) from.setMonth(from.getMonth() - spec.months);
    else from.setFullYear(from.getFullYear() - spec.years);

    // A window further back than a year gets daily bars: an hourly run over
    // five years is a quarter of a million decisions, which is neither fast
    // nor more informative.
    const interval = spec.years >= 1 ? "1d" : "1h";
    onRun({
      strategies: chosen,
      from: from.toISOString().slice(0, 10),
      to: to.toISOString().slice(0, 10),
      interval,
      chartRange: spec.chartRange,
    });
  };

  if (!chartable) {
    return (
      <Shell>
        <span style={{ fontSize: 12, color: "var(--ink-faint)" }}>
          A contract that has already resolved cannot be tested against honestly, so agents are not
          replayed on prediction markets. The chart is live; the agents trade the arena instead.
        </span>
      </Shell>
    );
  }

  return (
    <Shell>
      <div style={{ display: "flex", alignItems: "center", gap: 6, flexWrap: "wrap" }}>
        <span className="label" style={{ color: "var(--ink-faint)", fontSize: 9.5 }}>run</span>
        {STRATEGIES.map((strategy) => {
          const identity = identityFor(strategy);
          const on = chosen.includes(strategy);
          return (
            <button
              key={strategy}
              onClick={() => toggle(strategy)}
              title={identity.tagline}
              style={{
                fontSize: 11,
                padding: "3px 9px",
                borderRadius: 3,
                border: `1px solid ${on ? identity.color : "var(--rule)"}`,
                color: on ? identity.color : "var(--ink-faint)",
                background: on ? "var(--ground-inset)" : "transparent",
              }}
            >
              {strategy === "market_maker" ? "maker" : strategy === "event_binary" ? "event" : strategy}
            </button>
          );
        })}
      </div>

      <div style={{ display: "flex", alignItems: "center", gap: 6, flexWrap: "wrap" }}>
        <span className="label" style={{ color: "var(--ink-faint)", fontSize: 9.5 }}>over</span>
        <select
          value={window}
          onChange={(e) => setWindow(e.target.value)}
          style={{
            fontSize: 11,
            padding: "3px 7px",
            borderRadius: 3,
            background: "var(--ground-inset)",
            border: "1px solid var(--rule)",
            color: "var(--ink-muted)",
            fontFamily: "var(--mono)",
          }}
        >
          {WINDOWS.map((w) => (
            <option key={w.key} value={w.key}>{w.label}</option>
          ))}
        </select>
      </div>

      <span style={{ flex: 1 }} />

      {hasResult && !running && (
        <button onClick={onClear} style={{ fontSize: 11, color: "var(--ink-faint)" }}>
          clear
        </button>
      )}

      <button
        onClick={run}
        disabled={running || chosen.length === 0}
        style={{
          fontSize: 12,
          padding: "5px 15px",
          borderRadius: 4,
          fontWeight: 500,
          border: "none",
          background: chosen.length > 0 && !running ? "var(--amber)" : "var(--ground-inset)",
          color: chosen.length > 0 && !running ? "var(--ground)" : "var(--ink-faint)",
          whiteSpace: "nowrap",
        }}
      >
        {running ? "Running…" : `Run on ${symbol}`}
      </button>
    </Shell>
  );
}

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 14,
        padding: "8px 14px",
        borderBottom: "1px solid var(--rule-soft)",
        background: "var(--ground-raised)",
        flexWrap: "wrap",
      }}
    >
      {children}
    </div>
  );
}
