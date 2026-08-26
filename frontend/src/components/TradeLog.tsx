/** Fills, newest first. */

import type { Fill } from "../api/types";
import { money, price as fmtPrice, qty as fmtQty, shortDate, clockTime } from "../lib/format";

interface Props {
  fills: Fill[];
  showTime?: boolean;
  limit?: number;
}

const COLUMNS = "104px 96px 50px 92px 104px 76px 92px 44px";

export function TradeLog({ fills, showTime = false, limit = 30 }: Props) {
  if (fills.length === 0) {
    return (
      <div style={{ padding: "18px 0", color: "var(--ink-faint)", fontSize: 12 }}>no fills yet</div>
    );
  }

  return (
    <div>
      <div style={{ display: "grid", gridTemplateColumns: COLUMNS, paddingBottom: 7, borderBottom: "1px solid var(--rule)" }}>
        <div className="label">{showTime ? "time" : "date"}</div>
        <div className="label">symbol</div>
        <div className="label">side</div>
        <div className="label" style={{ textAlign: "right" }}>qty</div>
        <div className="label" style={{ textAlign: "right" }}>price</div>
        <div className="label" style={{ textAlign: "right" }}>fee</div>
        <div className="label" style={{ textAlign: "right" }}>realised</div>
        <div className="label" style={{ textAlign: "right" }}>vs</div>
      </div>

      {fills.slice(0, limit).map((fill, i) => (
        <div
          key={fill.id ?? i}
          style={{
            display: "grid",
            gridTemplateColumns: COLUMNS,
            padding: "8px 0",
            borderBottom: "1px solid var(--ground-inset)",
          }}
        >
          <div className="num" style={{ fontSize: 12, color: "var(--ink-muted)" }}>
            {showTime ? clockTime(fill.ts) : shortDate(fill.ts)}
          </div>
          <div className="num" style={{ fontSize: 12, overflow: "hidden", textOverflow: "ellipsis" }}>
            {fill.symbol}
          </div>
          <div
            className="num"
            style={{ fontSize: 12, color: fill.side === "buy" ? "var(--green)" : "var(--red)" }}
          >
            {fill.side.toUpperCase()}
          </div>
          <div className="num" style={{ fontSize: 12, textAlign: "right" }}>
            {fmtQty(fill.qty)}
          </div>
          <div className="num" style={{ fontSize: 12, textAlign: "right" }}>
            {fmtPrice(fill.price)}
          </div>
          <div className="num" style={{ fontSize: 12, textAlign: "right", color: "var(--ink-dim)" }}>
            {fill.fee.toFixed(2)}
          </div>
          <div
            className="num"
            style={{
              fontSize: 12,
              textAlign: "right",
              color:
                fill.realized_pnl > 0 ? "var(--green)" : fill.realized_pnl < 0 ? "var(--red)" : "var(--ink-faint)",
            }}
          >
            {fill.realized_pnl === 0 ? "—" : money(fill.realized_pnl)}
          </div>
          <div
            className="num"
            style={{ fontSize: 11, textAlign: "right", color: fill.vs_agent ? "var(--amber)" : "var(--ink-faint)" }}
            title={fill.vs_agent ? "traded against another agent" : "traded against seeded liquidity"}
          >
            {fill.vs_agent ? "A2A" : "liq"}
          </div>
        </div>
      ))}
    </div>
  );
}
