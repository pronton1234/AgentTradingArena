/**
 * Order book depth ladder.
 *
 * Depth is drawn as a bar behind each row rather than as a separate chart:
 * the number and its size are the same fact, and splitting them makes the
 * reader do the join. Levels holding agent orders are tinted amber, which is
 * the whole reason this panel is interesting — it shows the competitors sitting
 * in the book alongside the exchange-derived liquidity.
 */

import type { Book } from "../api/types";
import { price as fmtPrice, qty as fmtQty } from "../lib/format";

interface Props {
  book: Book | null;
  symbol: string;
  mid: number;
  spreadFrac: number;
  /** Prices at which this session's agents are resting orders. */
  agentPrices?: Set<number>;
  depth?: number;
}

export function OrderBook({ book, symbol, mid, spreadFrac, agentPrices, depth = 6 }: Props) {
  const allBids = Array.isArray(book?.bids) ? book!.bids : [];
  const allAsks = Array.isArray(book?.asks) ? book!.asks : [];

  if (allBids.length === 0 && allAsks.length === 0) {
    return (
      <div style={{ padding: "24px 0", color: "var(--ink-faint)", fontSize: 12, textAlign: "center" }}>
        no depth — market closed or awaiting a quote
      </div>
    );
  }

  const bids = allBids.slice(0, depth);
  const asks = allAsks.slice(0, depth);
  const maxQty = Math.max(...bids.map((l) => l[1]), ...asks.map((l) => l[1]), 1e-9);

  const Row = ({ level, side }: { level: [number, number]; side: "bid" | "ask" }) => {
    const [levelPrice, levelQty] = level;
    // Agent orders rest at prices the engine has already rounded to the tick,
    // so an exact match is the right comparison here.
    const hasAgent = agentPrices?.has(levelPrice) ?? false;
    return (
      <div
        style={{
          position: "relative",
          display: "grid",
          gridTemplateColumns: "1fr 1fr 44px",
          padding: "3px 0",
        }}
      >
        <div
          style={{
            position: "absolute",
            right: 0,
            top: 0,
            bottom: 0,
            width: `${Math.min(100, (levelQty / maxQty) * 100)}%`,
            background: hasAgent ? "var(--amber)" : side === "bid" ? "var(--green)" : "var(--red)",
            opacity: hasAgent ? 0.16 : 0.1,
          }}
        />
        <div
          className="num"
          style={{ position: "relative", fontSize: 12, color: side === "bid" ? "var(--green)" : "var(--red)" }}
        >
          {fmtPrice(levelPrice)}
        </div>
        <div className="num" style={{ position: "relative", fontSize: 12, textAlign: "right" }}>
          {fmtQty(levelQty)}
        </div>
        <div
          className="num"
          style={{
            position: "relative",
            fontSize: 11,
            textAlign: "right",
            color: hasAgent ? "var(--amber)" : "var(--ink-faint)",
          }}
        >
          {hasAgent ? "•" : "—"}
        </div>
      </div>
    );
  };

  return (
    <div>
      <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr 44px", paddingBottom: 6 }}>
        <div className="label">price</div>
        <div className="label" style={{ textAlign: "right" }}>
          size
        </div>
        <div className="label" style={{ textAlign: "right" }}>
          agent
        </div>
      </div>

      {/* Asks read upward from the touch, the way a book is conventionally
          drawn: best ask nearest the spread. */}
      <div style={{ display: "flex", flexDirection: "column-reverse" }}>
        {asks.map((level, i) => (
          <Row key={`a${i}`} level={level} side="ask" />
        ))}
      </div>

      <div
        style={{
          display: "flex",
          alignItems: "baseline",
          justifyContent: "space-between",
          padding: "8px 0",
          margin: "5px 0",
          borderTop: "1px solid var(--rule)",
          borderBottom: "1px solid var(--rule)",
        }}
      >
        <span className="num" style={{ fontSize: 15, color: "var(--amber)" }}>
          {fmtPrice(mid)}
        </span>
        <span className="num" style={{ fontSize: 10, color: "var(--ink-faint)" }}>
          {symbol} · {(spreadFrac * 10_000).toFixed(1)}bp
        </span>
      </div>

      <div>
        {bids.map((level, i) => (
          <Row key={`b${i}`} level={level} side="bid" />
        ))}
      </div>

      <div style={{ display: "flex", alignItems: "center", gap: 7, marginTop: 10 }}>
        <div style={{ width: 9, height: 9, background: "var(--amber)", opacity: 0.4 }} />
        <span style={{ fontSize: 10, color: "var(--ink-label)" }}>levels holding agent orders</span>
      </div>
    </div>
  );
}
