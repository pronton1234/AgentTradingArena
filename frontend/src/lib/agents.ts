/**
 * Who each agent is, in plain language.
 *
 * A visitor should be able to tell these four apart without reading a
 * paragraph. Each carries a one-line description of what it *does* (not how it
 * is implemented), the risk it runs, and a colour it keeps everywhere — chart
 * line, leaderboard swatch, reasoning card — so the same agent is recognisable
 * across the whole site without a legend.
 */

export interface AgentIdentity {
  /** What it does, in one line a non-trader understands. */
  tagline: string;
  /** The way this strategy loses money. Shown on the agent's own page. */
  risk: string;
  color: string;
  /** Two letters for the avatar. */
  initials: string;
}

const IDENTITIES: Record<string, AgentIdentity> = {
  momentum: {
    tagline: "Buys what's rising, sells what's falling",
    risk: "Being late — buying the top of a move that has already run",
    color: "var(--amber)",
    initials: "MO",
  },
  contrarian: {
    tagline: "Bets against extremes, expecting a bounce back",
    risk: "Catching a falling knife — a 'dislocation' that is really a repricing",
    color: "var(--blue)",
    initials: "CO",
  },
  market_maker: {
    tagline: "Offers to buy and sell at once, earning the gap between",
    risk: "Being filled only when the market is about to move against it",
    color: "var(--red)",
    initials: "MM",
  },
  event_binary: {
    tagline: "Trades yes/no outcomes when the odds look wrong",
    risk: "Overconfidence in its own estimate of the odds",
    color: "#9d8ec9",
    initials: "EV",
  },
  baseline: {
    tagline: "Buys once on day one and never trades again",
    risk: "Whatever the market does, it does",
    color: "var(--ink-dim)",
    initials: "BH",
  },
};

const FALLBACK: AgentIdentity = {
  tagline: "A submitted agent",
  risk: "Unknown",
  color: "var(--ink-dim)",
  initials: "??",
};

export function identityFor(strategy: string): AgentIdentity {
  return IDENTITIES[strategy] ?? FALLBACK;
}

/** Every strategy someone can run, in the order they are worth meeting. */
export const STRATEGIES = ["momentum", "contrarian", "market_maker", "event_binary"] as const;

/** A model name shortened to something a person reads at a glance. */
export function shortModel(model?: string | null): string {
  if (!model) return "";
  return model
    .replace(/^claude-/, "")
    .replace(/-\d{8}$/, "")
    .replace(/-4-5$/, " 4.5")
    .replace(/-5$/, " 5");
}
