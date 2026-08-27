/**
 * The tape.
 *
 * A slow horizontal crawl of what the majors are doing. It exists to make the
 * page feel like a live market rather than a static document, and to give
 * somebody who does not know what to search for something to click.
 *
 * Two copies of the list scroll side by side and the animation resets at the
 * halfway point, so it wraps seamlessly without ever stopping. A single list
 * translating from 0 to -100% visibly snaps back.
 *
 * It stops on hover — a moving target you are trying to click is a small
 * cruelty — and never animates at all for anyone who has asked for reduced
 * motion.
 */

import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import { money, percent } from "../lib/format";

/** What the tape follows when nobody has said otherwise. */
export const DEFAULT_TAPE = [
  "BTC-USD", "ETH-USD", "SOL-USD", "DOGE-USD", "XRP-USD",
  "AAPL", "NVDA", "TSLA", "MSFT", "SPY", "AMZN", "GOOGL",
];

interface Quote {
  symbol: string;
  last: number;
  change: number;
}

export function TickerTape({ onPick }: { onPick: (symbol: string) => void }) {
  const [quotes, setQuotes] = useState<Quote[]>([]);
  const [paused, setPaused] = useState(false);
  const reduced = useRef(
    typeof window !== "undefined" &&
      window.matchMedia?.("(prefers-reduced-motion: reduce)").matches,
  );

  useEffect(() => {
    let cancelled = false;

    const load = async () => {
      const results = await Promise.all(
        DEFAULT_TAPE.map(async (symbol) => {
          try {
            // A day of hourly bars: enough for a real day's move without
            // twelve heavy requests every refresh.
            const set = await api.candles(symbol, "1h", "5d");
            const bars = set.bars.slice(-24);
            if (bars.length < 2) return null;
            const first = bars[0]!.o || bars[0]!.c;
            const last = bars[bars.length - 1]!.c;
            return { symbol, last, change: first ? last / first - 1 : 0 };
          } catch {
            // A symbol the provider does not know simply does not appear.
            return null;
          }
        }),
      );
      if (!cancelled) setQuotes(results.filter((q): q is Quote => q !== null));
    };

    load();
    const timer = window.setInterval(load, 60_000);
    return () => { cancelled = true; window.clearInterval(timer); };
  }, []);

  if (quotes.length === 0) {
    return <div style={{ height: 30, borderBottom: "1px solid var(--rule)" }} />;
  }

  const running = !paused && !reduced.current;

  return (
    <div
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
      style={{
        overflow: "hidden",
        borderBottom: "1px solid var(--rule)",
        background: "var(--ground)",
        position: "relative",
        height: 30,
      }}
    >
      <div
        style={{
          display: "flex",
          width: "max-content",
          animation: running ? "tape 90s linear infinite" : "none",
        }}
      >
        {/* Twice, so the second copy is already on screen when the first
            finishes and the loop has nothing to snap back from. */}
        {[0, 1].map((copy) => (
          <div key={copy} style={{ display: "flex" }} aria-hidden={copy === 1}>
            {quotes.map((q) => (
              <button
                key={`${copy}-${q.symbol}`}
                onClick={() => onPick(q.symbol)}
                style={{
                  display: "flex",
                  alignItems: "center",
                  gap: 7,
                  padding: "0 16px",
                  height: 30,
                  whiteSpace: "nowrap",
                  fontSize: 11.5,
                }}
              >
                <span className="num" style={{ color: "var(--ink-dim)" }}>{q.symbol}</span>
                <span className="num" style={{ color: "var(--ink)" }}>
                  {money(q.last, q.last < 10 ? 4 : 2)}
                </span>
                <span
                  className="num"
                  style={{ color: q.change >= 0 ? "var(--green)" : "var(--red)" }}
                >
                  {percent(q.change, 2, true)}
                </span>
              </button>
            ))}
          </div>
        ))}
      </div>
    </div>
  );
}
