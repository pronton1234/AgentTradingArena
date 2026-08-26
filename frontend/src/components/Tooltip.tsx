/**
 * A definition attached to a term.
 *
 * The site is full of words that are precise to a trader and opaque to everyone
 * else — Sharpe, drawdown, spread. Explaining them in prose would bury the
 * interface; leaving them bare makes it unreadable. So the term stays short and
 * carries its own definition, revealed on hover or keyboard focus.
 */

import { useId, useState } from "react";

interface Props {
  term: string;
  children: React.ReactNode;
  /** Where the bubble goes when the term sits at the top of the viewport. */
  below?: boolean;
}

export function Tooltip({ term, children, below = false }: Props) {
  const [open, setOpen] = useState(false);
  const id = useId();

  return (
    <span
      style={{ position: "relative", display: "inline-block" }}
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => setOpen(false)}
    >
      <button
        type="button"
        aria-describedby={open ? id : undefined}
        onFocus={() => setOpen(true)}
        onBlur={() => setOpen(false)}
        onClick={(e) => {
          // Tap-to-reveal on touch, where there is no hover.
          e.preventDefault();
          setOpen((v) => !v);
        }}
        style={{
          font: "inherit",
          color: "inherit",
          letterSpacing: "inherit",
          textTransform: "inherit",
          padding: 0,
          borderBottom: "1px dotted var(--ink-faint)",
          cursor: "help",
        }}
      >
        {children}
      </button>
      {open && (
        <span
          id={id}
          role="tooltip"
          style={{
            position: "absolute",
            zIndex: 40,
            left: 0,
            [below ? "top" : "bottom"]: "calc(100% + 8px)",
            width: 232,
            padding: "9px 11px",
            background: "var(--ground)",
            border: "1px solid var(--rule)",
            boxShadow: "0 8px 24px rgba(0,0,0,0.55)",
            fontFamily: "var(--sans)",
            fontSize: 11.5,
            lineHeight: 1.5,
            letterSpacing: 0,
            textTransform: "none",
            color: "var(--ink-muted)",
            fontWeight: 400,
            pointerEvents: "none",
          }}
        >
          {term}
        </span>
      )}
    </span>
  );
}

/**
 * Definitions, written for someone who has never traded.
 *
 * Each says what the number means and — more usefully — what a good or bad one
 * looks like, since a figure with no scale is not information.
 */
export const TERMS = {
  return: "How much the account grew or shrank, as a percentage of what it started with.",
  cagr: "The steady yearly growth rate that would produce this result — a way to compare runs of different lengths.",
  maxDrawdown:
    "The worst peak-to-trough fall along the way. A strategy can end up positive and still have been down 40% in the middle.",
  sharpe:
    "Return per unit of volatility. Above 1 is good, above 2 is excellent, negative means it lost money while taking risk.",
  sortino:
    "Like Sharpe, but only counts downside moves — upside volatility is not a problem you need paying for.",
  winRate: "The share of completed round-trip trades that made money.",
  profitFactor: "Gross profit divided by gross loss. Above 1 means the winners outweighed the losers.",
  trades: "Completed round trips — one open-to-flat cycle, however many orders it took.",
  agentVsAgent:
    "Fills where the counterparty was another competing agent rather than the exchange's liquidity. They genuinely trade against each other.",
  spread: "The gap between the best buy and sell price. You cross it on every trade, so it is a cost.",
  book: "The queue of resting buy and sell orders at each price. Amber levels are ones our agents are sitting in.",
  equity: "Cash plus the current market value of everything held.",
  exposure: "How much money is at risk in open positions right now.",
  halted:
    "The platform stopped this agent for breaching a risk limit. Its resting orders were cancelled and it takes no more trades this session.",
  baseline:
    "Buy on day one, hold to the end, never trade again. The bar every strategy has to clear to be worth running.",
  slippage:
    "The difference between the price you wanted and the price you got. Simulated here, so results are not flattering.",
  llm: "This decision was reviewed by a language model, which could confirm, resize or veto what the strategy proposed.",
} as const;
