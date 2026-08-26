/** The standings. Shared by the live arena and a completed backtest. */

import type { LeaderboardRow } from "../api/types";
import { money, percent, signColor } from "../lib/format";

interface Props {
  rows: LeaderboardRow[];
  onSelect?: (agentId: number) => void;
  selected?: number;
  compact?: boolean;
}

const COLUMNS = "26px minmax(0, 1fr) 100px 84px 82px 60px 56px 76px";

export function Leaderboard({ rows, onSelect, selected, compact = false }: Props) {
  if (rows.length === 0) {
    return (
      <div style={{ padding: "20px 0", color: "var(--ink-faint)", fontSize: 12 }}>
        no agents in this session yet
      </div>
    );
  }

  return (
    <div>
      <div
        style={{
          display: "grid",
          gridTemplateColumns: COLUMNS,
          alignItems: "center",
          paddingBottom: 9,
          borderBottom: "1px solid var(--rule)",
        }}
      >
        <div className="label" />
        <div className="label">agent</div>
        <div className="label" style={{ textAlign: "right" }}>equity</div>
        <div className="label" style={{ textAlign: "right" }}>return</div>
        <div className="label" style={{ textAlign: "right" }}>max dd</div>
        <div className="label" style={{ textAlign: "right" }}>trades</div>
        <div className="label" style={{ textAlign: "right" }}>a2a</div>
        <div className="label" style={{ textAlign: "right" }}>state</div>
      </div>

      {rows.map((row) => {
        const halted = row.status === "halted" || row.status === "disqualified";
        const isSelected = selected === row.agent_id;
        return (
          <div
            key={row.agent_id}
            onClick={() => onSelect?.(row.agent_id)}
            style={{
              display: "grid",
              gridTemplateColumns: COLUMNS,
              alignItems: "center",
              padding: compact ? "9px 0" : "13px 0",
              borderBottom: "1px solid var(--rule-soft)",
              // A halted agent stays on the board, dimmed. Removing it would
              // hide the most interesting thing that happened in the session.
              opacity: halted ? 0.62 : 1,
              cursor: onSelect ? "pointer" : "default",
              background: isSelected ? "var(--ground-raised)" : undefined,
              boxShadow: isSelected ? "inset 2px 0 0 var(--amber)" : undefined,
            }}
          >
            <div className="num" style={{ fontSize: 13, color: row.rank === 1 ? "var(--amber)" : "var(--ink-faint)" }}>
              {row.rank}
            </div>
            <div style={{ minWidth: 0 }}>
              <div style={{ fontSize: 13, fontWeight: 600, overflow: "hidden", textOverflow: "ellipsis" }}>
                {row.agent_name}
              </div>
              <div className="num" style={{ fontSize: 10, color: "var(--ink-faint)", marginTop: 2 }}>
                {row.strategy}
              </div>
            </div>
            <div className="num" style={{ fontSize: 14, textAlign: "right" }}>
              {money(row.equity, 0)}
            </div>
            <div className="num" style={{ fontSize: 13, textAlign: "right", color: signColor(row.return_frac) }}>
              {percent(row.return_frac, 2, true)}
            </div>
            <div
              className="num"
              style={{
                fontSize: 13,
                textAlign: "right",
                color: row.max_drawdown > 0.25 ? "var(--red)" : "var(--ink-dim)",
              }}
            >
              {percent(row.max_drawdown, 1)}
            </div>
            <div className="num" style={{ fontSize: 13, textAlign: "right", color: "var(--ink-dim)" }}>
              {row.num_trades}
            </div>
            <div
              className="num"
              style={{ fontSize: 13, textAlign: "right", color: row.agent_vs_agent > 0 ? "var(--amber)" : "var(--ink-faint)" }}
            >
              {row.agent_vs_agent}
            </div>
            <div style={{ textAlign: "right" }}>
              <span
                style={{
                  fontSize: 9,
                  letterSpacing: "0.1em",
                  color: halted ? "var(--red)" : "var(--green)",
                  border: `1px solid ${halted ? "#55302a" : "#2d4f3f"}`,
                  padding: "3px 7px",
                }}
              >
                {row.status.toUpperCase()}
              </span>
            </div>
          </div>
        );
      })}
    </div>
  );
}
