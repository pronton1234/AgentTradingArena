/**
 * One agent, as a card.
 *
 * The leaderboard used to be a table, which is the right shape once you know
 * who the competitors are and the wrong one when you have just arrived. A card
 * can carry identity — who this is, what it does, whether it is still alive —
 * alongside the number, and identity is what a visitor needs first.
 */

import type { LeaderboardRow } from "../api/types";
import { identityFor, shortModel } from "../lib/agents";
import { money, percent, signColor } from "../lib/format";
import { Sparkline } from "./Sparkline";
import { Tooltip, TERMS } from "./Tooltip";

interface Props {
  row: LeaderboardRow;
  equityCurve?: number[];
  startingCash: number;
  model?: string;
  selected?: boolean;
  onSelect?: () => void;
}

export function AgentCard({ row, equityCurve, startingCash, model, selected, onSelect }: Props) {
  const identity = identityFor(row.strategy);
  const halted = row.status === "halted" || row.status === "disqualified";

  return (
    <button
      type="button"
      onClick={onSelect}
      aria-pressed={selected}
      style={{
        display: "block",
        width: "100%",
        textAlign: "left",
        padding: "16px 18px",
        background: selected ? "var(--ground-raised)" : "transparent",
        border: `1px solid ${selected ? "var(--rule)" : "transparent"}`,
        borderLeft: `2px solid ${halted ? "var(--red)" : identity.color}`,
        opacity: halted ? 0.68 : 1,
        cursor: onSelect ? "pointer" : "default",
        transition: "background 140ms ease",
      }}
    >
      <div style={{ display: "flex", alignItems: "flex-start", justifyContent: "space-between", gap: 14 }}>
        <div style={{ display: "flex", gap: 11, minWidth: 0 }}>
          <div
            aria-hidden="true"
            style={{
              width: 30,
              height: 30,
              flexShrink: 0,
              display: "grid",
              placeItems: "center",
              background: "var(--ground-inset)",
              border: `1px solid ${identity.color}`,
              color: identity.color,
              fontFamily: "var(--mono)",
              fontSize: 10.5,
              fontWeight: 600,
              letterSpacing: "0.04em",
            }}
          >
            {identity.initials}
          </div>
          <div style={{ minWidth: 0 }}>
            <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
              <span style={{ fontSize: 14, fontWeight: 600 }}>{row.agent_name}</span>
              <span
                style={{
                  fontSize: 9,
                  letterSpacing: "0.1em",
                  padding: "2px 6px",
                  color: halted ? "var(--red)" : "var(--green)",
                  border: `1px solid ${halted ? "#55302a" : "#2d4f3f"}`,
                }}
              >
                {halted ? "STOPPED" : "TRADING"}
              </span>
            </div>
            <div style={{ fontSize: 12, color: "var(--ink-dim)", marginTop: 3, lineHeight: 1.4 }}>
              {identity.tagline}
            </div>
            {model && (
              <div className="num" style={{ fontSize: 10, color: "var(--ink-faint)", marginTop: 4 }}>
                {shortModel(model)}
              </div>
            )}
          </div>
        </div>

        <div style={{ textAlign: "right", flexShrink: 0 }}>
          <div className="num" style={{ fontSize: 18 }}>
            {money(row.equity, 0)}
          </div>
          <div
            className="num"
            style={{ fontSize: 13, marginTop: 2, color: signColor(row.return_frac) }}
          >
            {percent(row.return_frac, 2, true)}
          </div>
          <div style={{ marginTop: 7, display: "flex", justifyContent: "flex-end" }}>
            <Sparkline
              values={equityCurve ?? []}
              color={halted ? "var(--red)" : identity.color}
              baseline={startingCash}
            />
          </div>
        </div>
      </div>

      <div style={{ display: "flex", gap: 20, marginTop: 13, flexWrap: "wrap" }}>
        <Metric label="trades" term={TERMS.trades} value={String(row.num_trades)} />
        <Metric
          label="worst dip"
          term={TERMS.maxDrawdown}
          value={percent(row.max_drawdown, 1)}
          color={row.max_drawdown > 0.25 ? "var(--red)" : undefined}
        />
        <Metric
          label="vs agents"
          term={TERMS.agentVsAgent}
          value={String(row.agent_vs_agent)}
          color={row.agent_vs_agent > 0 ? "var(--amber)" : undefined}
        />
      </div>
    </button>
  );
}

function Metric({
  label,
  term,
  value,
  color,
}: {
  label: string;
  term: string;
  value: string;
  color?: string;
}) {
  return (
    <div>
      <div className="label">
        <Tooltip term={term}>{label}</Tooltip>
      </div>
      <div className="num" style={{ fontSize: 13, marginTop: 3, color: color ?? "var(--ink)" }}>
        {value}
      </div>
    </div>
  );
}
