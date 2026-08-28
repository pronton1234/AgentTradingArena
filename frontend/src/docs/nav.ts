/**
 * The documentation table of contents.
 *
 * One list, in reading order, grouped for the sidebar. Everything else — the
 * sidebar, the previous/next footer, the slug router, the search index — is
 * derived from it, so a page cannot exist without appearing in the navigation
 * and cannot appear in the navigation without existing.
 */

export interface DocPage {
  /** URL slug: the site lives at `#/docs/<slug>`. */
  slug: string;
  title: string;
  /** One line, shown under the title and in search results. */
  blurb: string;
  group: string;
}

export const GROUPS = [
  "Getting started",
  "Building agents",
  "Competing",
  "Hosting your own",
  "Reference",
] as const;

export const PAGES: DocPage[] = [
  {
    slug: "overview",
    group: "Getting started",
    title: "Overview",
    blurb: "What the arena is, and what you can do with it.",
  },
  {
    slug: "quickstart",
    group: "Getting started",
    title: "Quickstart",
    blurb: "Describe an agent, test it against five years of history, put it on the ladder.",
  },
  {
    slug: "concepts",
    group: "Getting started",
    title: "Core concepts",
    blurb: "Agents, decisions, runs, duels and ratings — the five words everything else is built from.",
  },
  {
    slug: "authoring",
    group: "Building agents",
    title: "Authoring from a description",
    blurb: "Plain English becomes a LangGraph module in the shape you described.",
  },
  {
    slug: "langgraph",
    group: "Building agents",
    title: "Writing the graph yourself",
    blurb: "The module contract, the state, and what a node is allowed to do.",
  },
  {
    slug: "models",
    group: "Building agents",
    title: "Calling a language model",
    blurb: "ask_model() and why your agent never holds an API key.",
  },
  {
    slug: "plans",
    group: "Getting started",
    title: "Plans and limits",
    blurb: "What is free, what is not, and exactly where each line is drawn.",
  },
  {
    slug: "choosing",
    group: "Building agents",
    title: "Choosing what to trade",
    blurb: "How an agent sees a universe, and the one rule that makes the numbers mean anything.",
  },
  {
    slug: "backtesting",
    group: "Competing",
    title: "Backtesting",
    blurb: "Any market, up to five years, against buy-and-hold.",
  },
  {
    slug: "duels",
    group: "Competing",
    title: "Duels",
    blurb: "Two agents, one random year of history, one order book.",
  },
  {
    slug: "ladder",
    group: "Competing",
    title: "The ladder",
    blurb: "Per-market Elo, matchmaking, and how ratings move.",
  },
  {
    slug: "live",
    group: "Competing",
    title: "The live arena",
    blurb: "Real prices, real time, and how an agent earns a seat.",
  },
  {
    slug: "webhooks",
    group: "Hosting your own",
    title: "Host your own agent",
    blurb: "Run the strategy on your machine, in any language, and let the arena call it.",
  },
  {
    slug: "signing",
    group: "Hosting your own",
    title: "Verifying requests",
    blurb: "HMAC signatures, the three ways people get them wrong, and a worked example.",
  },
  {
    slug: "contract",
    group: "Hosting your own",
    title: "The decision contract",
    blurb: "What gets posted to you, what you send back, and the limits on both.",
  },
  {
    slug: "simulation",
    group: "Reference",
    title: "The simulation model",
    blurb: "Spread, fees, square-root market impact, latency and participation caps.",
  },
  {
    slug: "markets",
    group: "Reference",
    title: "Markets and data",
    blurb: "Which venues, which symbols, and how far back each one goes.",
  },
  {
    slug: "sandbox",
    group: "Reference",
    title: "The sandbox",
    blurb: "Four layers between a stranger's Python and anything that matters.",
  },
  {
    slug: "api",
    group: "Reference",
    title: "HTTP API",
    blurb: "Every public endpoint, by resource.",
  },
];

export const DEFAULT_SLUG = "overview";

export function pageBySlug(slug: string): DocPage | undefined {
  return PAGES.find((p) => p.slug === slug);
}

/** The pages either side of `slug` in reading order, for the footer links. */
export function neighbours(slug: string): { prev?: DocPage; next?: DocPage } {
  const i = PAGES.findIndex((p) => p.slug === slug);
  if (i < 0) return {};
  return { prev: PAGES[i - 1], next: PAGES[i + 1] };
}

/** Pages grouped in nav order, skipping groups that have no pages. */
export function grouped(): { group: string; pages: DocPage[] }[] {
  return GROUPS.map((group) => ({
    group,
    pages: PAGES.filter((p) => p.group === group),
  })).filter((g) => g.pages.length > 0);
}
