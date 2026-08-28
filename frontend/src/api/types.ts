/**
 * Wire types.
 *
 * Hand-written to mirror the Go platform's JSON, which in turn mirrors the Rust
 * engine's. The shared fixtures under `schemas/fixtures/` are what keep the
 * four hand-written type sets in step; `src/api/contract.test.ts` validates
 * these against the same files the Rust and Python suites use.
 */

export type AssetClass = "crypto" | "equity" | "event" | "future";
export type Settlement = "continuous" | "binary";
export type AgentStatus = "active" | "halted" | "disqualified";

export interface Instrument {
  symbol: string;
  class: AssetClass;
  settlement: Settlement;
  venue: string;
  tick_size: number;
  lot_size: number;
  quote_currency: string;
  calendar_id?: string;
  expiry?: number;
  event_title?: string;
  shortable: boolean;
  source?: string;
}

export interface Tick {
  symbol: string;
  ts: number;
  bid: number;
  ask: number;
  last: number;
  volume: number;
  is_open: boolean;
}

export interface BookLevel {
  0: number;
  1: number;
}

export interface Book {
  bids: [number, number][];
  asks: [number, number][];
}

export interface InstrumentState {
  symbol: string;
  class: string;
  settlement: string;
  venue: string;
  is_open: boolean;
  shortable: boolean;
  expiry: number | null;
  bid: number;
  ask: number;
  last: number;
  mid: number;
  volume: number;
  spread_frac: number;
  book: Book | null;
  technicals?: Technicals;
  history?: HistoryBar[];
}

export interface Technicals {
  last: number;
  sma_fast: number | null;
  sma_slow: number | null;
  rsi: number | null;
  atr: number | null;
  zscore: number | null;
  realized_vol: number | null;
  momentum: number | null;
  trend_strength: number | null;
}

export interface HistoryBar {
  ts: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
}

export interface Position {
  symbol: string;
  qty: number;
  avg_price: number;
  mark: number;
  unrealized_pnl: number;
  realized_pnl: number;
  notional: number;
}

export interface Fill {
  id?: number;
  session_id?: string;
  agent_id?: number;
  ts: number;
  symbol: string;
  side: string;
  qty: number;
  price: number;
  fee: number;
  realized_pnl: number;
  vs_agent: boolean;
}

export interface LeaderboardRow {
  agent_id: number;
  agent_name: string;
  strategy: string;
  equity: number;
  return_frac: number;
  realized_pnl: number;
  sharpe: number;
  max_drawdown: number;
  num_trades: number;
  agent_vs_agent: number;
  status: AgentStatus;
  rank: number;
}

export interface ReasoningEvent {
  id?: number;
  session_id?: string;
  agent_id: number;
  agent_name: string;
  ts: number;
  tick: number;
  thesis: string;
  explanation: string;
  confidence: number;
  signals?: Record<string, unknown>;
  decided_by: string;
  used_llm: boolean;
  model?: string;
  latency_ms: number;
  actions: string[];
  rejections: string[];
}

export interface ArenaAgent {
  agent_id: number;
  name: string;
  strategy: string;
  halted: boolean;
  halt_reason: string;
  llm_calls: number;
  decisions: number;
  equity?: number;
  cash?: number;
  positions?: Position[];
  open_orders?: unknown[];
  recent_trades?: Fill[];
  realized_pnl?: number;
  unrealized_pnl?: number;
}

export interface ArenaSnapshot {
  running: boolean;
  session_id?: string;
  tick?: number;
  tick_interval?: string;
  started_at?: string;
  starting_cash?: number;
  agents?: ArenaAgent[];
  leaderboard?: LeaderboardRow[];
  instruments?: InstrumentState[];
  ts?: number;
}

// --- backtests -------------------------------------------------------------

export type SessionStatus = "queued" | "running" | "done" | "failed";

export interface Session {
  id: string;
  kind: string;
  status: SessionStatus;
  symbols: string[];
  starting_cash: number;
  created_at: string;
  started_at?: string;
  ended_at?: string;
  error?: string;
  progress: number;
}

export interface Metrics {
  total_return: number;
  cagr: number;
  volatility: number;
  sharpe: number;
  sortino: number;
  max_drawdown: number;
  max_drawdown_duration_periods: number;
  calmar: number;
  win_rate: number;
  profit_factor: number | null;
  avg_win: number;
  avg_loss: number;
  best_trade: number;
  worst_trade: number;
  expectancy: number;
  num_trades: number;
  num_periods: number;
}

export interface EquityPoint {
  ts: number;
  equity: number;
  cash: number;
  gross_exposure: number;
  drawdown: number;
}

export interface RoundTrip {
  symbol: string;
  opened_ts: number;
  closed_ts: number;
  pnl: number;
  fees: number;
  forced_close: boolean;
}

export interface AgentResult {
  agent_id: number;
  agent_name: string;
  strategy: string;
  starting_cash: number;
  final_equity: number;
  metrics: Metrics;
  equity_curve: EquityPoint[];
  fills: Fill[];
  round_trips: RoundTrip[];
  reasoning: ReasoningEvent[];
  rejection_counts: [string, number][];
  agent_vs_agent_fills: number;
  llm_calls: number;
}

export interface FillModel {
  half_spread_bps: number;
  impact_coef: number;
  volatility: number;
  taker_fee_bps: number;
  maker_fee_bps: number;
  latency_ms: number;
  participation_cap: number;
}

export interface BacktestResult {
  session_id: string;
  symbols: string[];
  interval: string;
  from_ts: number;
  to_ts: number;
  bars: number;
  starting_cash: number;
  agents: AgentResult[];
  baseline: AgentResult;
  fill_model: FillModel;
  elapsed_ms: number;
}

// --- websocket -------------------------------------------------------------

export interface WsMessage<T = unknown> {
  topic: string;
  ts: number;
  data: T;
}

// --- authoring -------------------------------------------------------------

/** One node-and-edge view of a graph, as LangGraph reports it. */
export interface GraphShape {
  nodes: string[];
  edges: GraphEdge[];
}

export interface GraphEdge {
  source: string;
  target: string;
  /** True when the edge is only taken under some condition. */
  conditional: boolean;
}

/**
 * The result of asking the agent service to write or check an agent.
 *
 * `ok` false is a normal, expected outcome — the editor renders `error` beside
 * the code so the author can fix it. It is not a transport failure.
 */
/** One exchange in the builder conversation. */
export interface BuildTurn {
  role: "user" | "assistant";
  content: string;
  /**
   * Whether the code this turn produced actually ran. A turn can explain a
   * change clearly and still leave the module broken, and the conversation
   * should show both.
   */
  ok?: boolean;
  failed?: boolean;
}

export interface AuthoredAgent {
  code: string;
  ok: boolean;
  error: string;
  /** What the editor says it changed. Only on a revision. */
  said?: string;
  nodes: string[];
  edges: GraphEdge[];
  /** The decision the code produced against the shared fixture bundle. */
  sample: {
    actions: Array<Record<string, unknown>>;
    thesis: string;
    confidence?: number;
  } | null;
  /** One line lifted from the module docstring. */
  summary: string;
}

export interface AgentVersion {
  id: number;
  agent_id: number;
  version: number;
  code?: string;
  description?: string;
  summary?: string;
  graph?: GraphShape;
  is_current: boolean;
  created_at: string;
}

export interface SavedAgent {
  id: number;
  name: string;
  kind: string;
  strategy: string;
  status: AgentStatus;
  created_at: string;
}

// --- duels and the ladder --------------------------------------------------

export type Market = "crypto" | "equity";
export type DuelOutcome = "challenger_wins" | "opponent_wins" | "draw";

export interface LadderEntry {
  rank: number;
  agent_id: number;
  agent_name: string;
  kind: string;
  owner_label?: string;
  market: string;
  rating: number;
  /** A word for the number, because "1240" means nothing on its own. */
  tier: string;
  games: number;
  wins: number;
  losses: number;
  draws: number;
  /** True for the example agents, whose ratings are pegged. */
  fixed: boolean;
}

export interface Duel {
  id: string;
  market: string;
  seed: number;
  challenger_id: number;
  opponent_id: number;
  interference: boolean;
  status: string;
  outcome?: DuelOutcome;
  margin: number;
  from_ts: number;
  to_ts: number;
  error?: string;
  created_at: string;
  finished_at?: string;
}

export interface RatingUpdate {
  agent_id: number;
  market: string;
  before: number;
  after: number;
  delta: number;
}

export interface DuelSide {
  result: AgentResult;
  /** Failed three decisions in a row and was dropped for the remainder. */
  forfeited: boolean;
  failed_decisions: number;
}

/** The whole recording, which is what the browser animates. */
export interface DuelReplay {
  duel_id: string;
  seed: number;
  symbols: string[];
  interval: string;
  from_ts: number;
  to_ts: number;
  bars: number;
  starting_cash: number;
  interference: boolean;
  challenger: DuelSide;
  opponent: DuelSide;
  baseline: AgentResult;
  outcome: DuelOutcome;
  margin: number;
  agent_vs_agent_fills: number;
  elapsed_ms: number;
}

export interface DuelFought {
  duel: Duel;
  rating_updates: RatingUpdate[];
}

// --- the webhook contract --------------------------------------------------

/** What "test my webhook" found. */
export interface WebhookTestResult {
  ok: boolean;
  sent: {
    url: string;
    timestamp: string;
    signature: string;
    body_bytes: number;
  };
  status_code?: number;
  latency_ms: number;
  decision?: {
    actions: Array<Record<string, unknown>>;
    reasoning: { thesis: string; explanation?: string };
  };
  raw?: string;
  /** What went wrong, in the arena's own words. */
  problem?: string;
  /** What to do about it, in a sentence. */
  hint?: string;
}

// --- candles ---------------------------------------------------------------

export type CandleInterval = "1m" | "5m" | "15m" | "1h" | "6h" | "1d";

export interface Candle {
  ts: number;
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
}

/** What resolutions a symbol can be asked for, and how far back each reaches. */
export interface Reach {
  interval: CandleInterval;
  /** Days of history. Zero means no practical limit. */
  max_days: number;
}

export interface CandleSet {
  symbol: string;
  class: string;
  interval: CandleInterval;
  bars: Candle[];
  available: Reach[];
  /** True when the request asked for more history than the provider has. */
  truncated?: boolean;
  source: string;
  /**
   * For an event contract: when it opened and when it settles, in nanoseconds.
   * Absent for markets that have always existed. A contract that opened last
   * week cannot show a year, and the controls use these to say so rather than
   * offering a button that quietly returns the same eight days.
   */
  opened_at?: number;
  closes_at?: number;
}

/** One instrument the search box found. */
export interface Match {
  symbol: string;
  name: string;
  class: string;
  venue: string;
  /** Quote currency, exchange, or a contract's close date. */
  detail?: string;
  /** Whether bars can be drawn. True for every venue the platform serves. */
  chartable: boolean;
}

/**
 * Plans, and where the signed-in visitor stands against them.
 *
 * The numbers come from the server rather than being restated here, so a badge
 * saying "1 backtest left" cannot drift from the rule that actually refuses the
 * run.
 */
export interface Plan {
  tier: string;
  name: string;
  price_cents: number;
  pitch: string;
  backtests_per_month: number;
  backtests_ever: number;
  can_author: boolean;
  agents: number;
  can_duel: boolean;
  features: string[];
}

export interface BillingUsage {
  backtests_this_month: number;
  backtests_ever: number;
  agents: number;
}

export interface Billing {
  plans: Plan[];
  /** False when this deployment takes no money, in which case nothing is gated. */
  enabled: boolean;
  tier: string;
  signed_in?: boolean;
  usage?: BillingUsage;
  subscription_status?: string;
  /** Whether there is a Stripe customer to send to the billing portal. */
  can_manage?: boolean;
}

/** -1 means a limit that is not enforced. */
export const UNMETERED = -1;

/**
 * One prediction market, described the way the venue selling it describes it.
 *
 * A stock is an instrument with a price. A prediction market is a question with
 * outcomes, and the price is a probability attached to one of them — so the
 * shape of this is a question, an outcome, and the other answers, not an OHLC
 * bar with a ticker on it.
 */
export interface EventMarket {
  ticker: string;
  event_ticker: string;
  event_title: string;
  question: string;
  outcome: string;
  category?: string;
  /** Probabilities in [0,1]. Yes and no sum to one. */
  yes_bid: number;
  yes_ask: number;
  last: number;
  volume: number;
  volume_24h: number;
  open_interest: number;
  opens_at?: number;
  closes_at?: number;
  status?: string;
  /** How it resolves, in the venue's words. */
  rules?: string;
  siblings?: EventOutcome[];
}

export interface EventOutcome {
  ticker: string;
  outcome: string;
  last: number;
  yes_bid: number;
  yes_ask: number;
  volume: number;
}

/** One of your agents trading real prices with paper money. */
export interface LiveRun {
  id: string;
  agent_id: number;
  agent_name: string;
  symbols: string[];
  starting_cash: number;
  /** How long between decisions. */
  tick_seconds: number;
  status: "running" | "stopped" | "expired" | "failed";
  /** Whether it appears on the public arena. Off unless the owner says so. */
  public: boolean;
  error?: string;
  created_at: string;
  expires_at: string;
  stopped_at?: string;
}

/** One live run, with everything needed to watch it. */
export interface LiveRunDetail {
  run: LiveRun;
  /** True while it is actually trading on this machine. */
  live: boolean;
  /** Equity over the life of the run, oldest first. */
  equity: EquityPoint[];
  /** What it has been thinking, newest first. */
  reasoning: ReasoningEvent[];
}

export interface LiveRunList {
  runs: LiveRun[];
  /** How many may run at once on this account. */
  limit: number;
}

/**
 * A provider key you have stored.
 *
 * The key itself never comes back — only enough to recognise which one it is.
 */
export interface ModelKey {
  id: number;
  provider: string;
  /** Stable and non-reversible: "still the same key" without the key. */
  fingerprint: string;
  /** The last few characters, for telling two apart in a list. */
  hint: string;
  base_url?: string;
  model?: string;
}

/** A named pool an agent can be asked to choose from. */
export interface Universe {
  name: string;
  label: string;
  note?: string;
  /** When the membership was compiled. A dated snapshot, not a live index. */
  as_of?: string;
  count: number;
  class: string;
}
