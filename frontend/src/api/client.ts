/** REST client and the live WebSocket. */

import type {
  AgentVersion,
  ArenaSnapshot,
  AuthoredAgent,
  BacktestResult,
  Fill,
  Instrument,
  LeaderboardRow,
  ReasoningEvent,
  CandleInterval,
  CandleSet,
  Match,
  Duel,
  DuelFought,
  DuelReplay,
  GraphShape,
  LadderEntry,
  Market,
  SavedAgent,
  WebhookTestResult,
  Session,
  WsMessage,
  Billing,
  BuildTurn,
  EventMarket,
  LiveRun,
  LiveRunDetail,
  LiveRunList,
  ModelKey,
  Universe,
} from "./types";

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    /**
     * The cheapest plan that would have allowed this, when the server refused
     * on those grounds. Carried on the error rather than fished out at each
     * call site, so any handler can offer the upgrade without knowing which
     * endpoint it came from.
     */
    readonly upgrade?: string,
  ) {
    super(message);
    this.name = "ApiError";
  }

  /** 402: not "you may never", but "not on this plan". */
  get isPaywall(): boolean {
    return this.status === 402;
  }
}

async function get<T>(path: string, signal?: AbortSignal): Promise<T> {
  const response = await fetch(path, { signal });
  if (!response.ok) {
    // Surface the server's own message where it sent one — "no such backtest"
    // is far more useful in the UI than "HTTP 404".
    let detail = `HTTP ${response.status}`;
    let upgrade: string | undefined;
    try {
      const body = (await response.json()) as { error?: string; upgrade?: string };
      if (body.error) detail = body.error;
      upgrade = body.upgrade;
    } catch {
      /* body was not JSON; the status is all we have */
    }
    throw new ApiError(detail, response.status, upgrade);
  }
  return (await response.json()) as T;
}

async function post<T>(path: string, body: unknown): Promise<T> {
  const response = await fetch(path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!response.ok) {
    let detail = `HTTP ${response.status}`;
    let upgrade: string | undefined;
    try {
      const parsed = (await response.json()) as { error?: string; upgrade?: string };
      if (parsed.error) detail = parsed.error;
      upgrade = parsed.upgrade;
    } catch {
      /* not JSON */
    }
    throw new ApiError(detail, response.status, upgrade);
  }
  return (await response.json()) as T;
}

async function del<T>(path: string): Promise<T> {
  const response = await fetch(path, { method: "DELETE" });
  if (!response.ok) {
    let detail = `HTTP ${response.status}`;
    let upgrade: string | undefined;
    try {
      const parsed = (await response.json()) as { error?: string; upgrade?: string };
      if (parsed.error) detail = parsed.error;
      upgrade = parsed.upgrade;
    } catch {
      /* not JSON */
    }
    throw new ApiError(detail, response.status, upgrade);
  }
  return (await response.json()) as T;
}

/**
 * Coerce a possibly-null array into an array.
 *
 * The server's contract is that lists are always lists, and it is tested. This
 * exists because a dashboard should degrade rather than white-screen when one
 * field of one event comes back in a shape it did not expect — a whole page of
 * live market data is too much to lose over a missing bracket.
 */
function list<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : [];
}

function normalizeReasoning(events: ReasoningEvent[] | null): ReasoningEvent[] {
  return list(events).map((e) => ({
    ...e,
    actions: list(e.actions),
    rejections: list(e.rejections),
  }));
}

export const api = {
  health: () => get<{ status: string; version: string; live_session: string }>("/api/health"),
  instruments: () => get<Instrument[] | null>("/api/instruments").then(list),

  arena: () => get<ArenaSnapshot>("/api/arena"),
  leaderboard: () => get<LeaderboardRow[] | null>("/api/arena/leaderboard").then(list),
  reasoning: (limit = 60) =>
    get<ReasoningEvent[] | null>(`/api/arena/reasoning?limit=${limit}`).then(normalizeReasoning),
  arenaFills: (limit = 100) => get<Fill[] | null>(`/api/arena/fills?limit=${limit}`).then(list),

  backtests: (limit = 25) => get<Session[] | null>(`/api/backtests?limit=${limit}`).then(list),
  backtest: (id: string) => get<Session>(`/api/backtests/${encodeURIComponent(id)}`),
  backtestResult: (id: string) =>
    get<BacktestResult>(`/api/backtests/${encodeURIComponent(id)}/result`),
  submitBacktest: (body: unknown) => post<Session>("/api/backtests", body),

  /**
   * One prediction market: the question, the outcome, the other answers, and
   * the rules that decide it.
   */
  eventMarket: (ticker: string, signal?: AbortSignal) =>
    get<EventMarket>(`/api/events/${encodeURIComponent(ticker)}`, signal),

  /** The pools an agent can be asked to choose from. */
  universes: (signal?: AbortSignal) =>
    get<{ universes: Universe[] }>("/api/universes", signal).then((d) => d.universes),

  // --- model keys ------------------------------------------------------------

  /** Which providers you have configured. Never the keys themselves. */
  modelKeys: (signal?: AbortSignal) => get<ModelKey[]>("/api/me/model-keys", signal),

  /** Store a provider key. Encrypted before it touches disk. */
  putModelKey(body: { provider: string; key: string; base_url?: string; model?: string }) {
    return post<ModelKey>("/api/me/model-keys", body);
  },

  deleteModelKey(provider: string): Promise<{ deleted: string }> {
    return del<{ deleted: string }>(`/api/me/model-keys/${encodeURIComponent(provider)}`);
  },

  // --- live runs -------------------------------------------------------------

  /** Your agents trading live, and how many you may have at once. */
  liveRuns: (signal?: AbortSignal) => get<LiveRunList>("/api/live-runs", signal),

  /** Put an agent to work on real prices. */
  startLiveRun(body: {
    agent_id: number;
    symbols: string[];
    starting_cash: number;
    tick_seconds: number;
    public: boolean;
  }): Promise<LiveRun> {
    return post<LiveRun>("/api/live-runs", body);
  },

  /** One run: its equity curve and what it has been thinking. */
  liveRun: (id: string, signal?: AbortSignal) =>
    get<LiveRunDetail>(`/api/live-runs/${encodeURIComponent(id)}`, signal),

  stopLiveRun: (id: string) =>
    post<{ stopped: boolean }>(`/api/live-runs/${encodeURIComponent(id)}/stop`, {}),

  setLiveRunPublic: (id: string, isPublic: boolean) =>
    post<{ public: boolean }>(`/api/live-runs/${encodeURIComponent(id)}/visibility`, {
      public: isPublic,
    }),

  /** Plans, and where the caller currently stands against them. */
  billing: (signal?: AbortSignal) => get<Billing>("/api/billing/plans", signal),
  /** Returns the Stripe URL to send somebody to. */
  checkout: (tier: string) => post<{ url: string }>("/api/billing/checkout", { tier }),
  /** Stripe's own screen for changing or cancelling a plan. */
  billingPortal: () => post<{ url: string }>("/api/billing/portal", {}),
  sessionEquity: (sessionId: string, agentId: number) =>
    get<{ ts: number; equity: number }[] | null>(
      `/api/sessions/${encodeURIComponent(sessionId)}/equity?agent=${agentId}`,
    ).then(list),
  // --- the webhook contract --------------------------------------------------

  /**
   * The decision request every language validates against.
   *
   * Fetched rather than bundled: the docs page shows the same file the engine,
   * the platform and the agents all check themselves against, so the
   * documentation cannot drift from the contract.
   */
  decisionRequestFixture(signal?: AbortSignal): Promise<Record<string, unknown>> {
    return get("/api/contract/decision-request", signal);
  },

  signatureFixture(signal?: AbortSignal): Promise<{
    api_key: string;
    signing_secret: string;
    timestamp: string;
    body: string;
    signature: string;
  }> {
    return get("/api/contract/signature", signal);
  },

  /** Send the arena's own request at a URL and report exactly what came back. */
  testWebhook(url: string, apiKey: string): Promise<WebhookTestResult> {
    return post<WebhookTestResult>("/api/webhooks/test", { url, api_key: apiKey });
  },

  // --- candles ---------------------------------------------------------------

  /**
   * OHLCV bars for one symbol.
   *
   * `range` is a named window the server understands (1d, 5d, 1mo, 1y, 5y…).
   * The response says which other resolutions exist for that symbol, so the UI
   * can offer only the ones that will work rather than failing on the rest.
   */
  candles(
    symbol: string,
    interval: CandleInterval,
    range: string,
    signal?: AbortSignal,
    assetClass?: string,
  ): Promise<CandleSet> {
    // The class hint comes from the search result that was picked, so a symbol
    // the platform has never followed still charts.
    const hint = assetClass ? `&class=${encodeURIComponent(assetClass)}` : "";
    return get<CandleSet>(
      `/api/candles/${encodeURIComponent(symbol)}?interval=${interval}&range=${range}${hint}`,
      signal,
    );
  },

  /**
   * Bars between two exact moments.
   *
   * A backtest result needs the window it actually covered, not a named range
   * anchored to today — otherwise the trades fall outside the chart.
   */
  candlesBetween(
    symbol: string,
    interval: CandleInterval,
    fromNs: number,
    toNs: number,
    signal?: AbortSignal,
  ): Promise<CandleSet> {
    return get<CandleSet>(
      `/api/candles/${encodeURIComponent(symbol)}?interval=${interval}&from=${fromNs}&to=${toNs}`,
      signal,
    );
  },

  /** Find something to trade, across crypto, stocks and prediction markets. */
  searchInstruments(term: string, signal?: AbortSignal): Promise<{ matches: Match[] }> {
    return get(`/api/search?q=${encodeURIComponent(term)}`, signal);
  },

  // --- duels and the ladder -------------------------------------------------

  ladder(market: Market, signal?: AbortSignal): Promise<{ market: string; entries: LadderEntry[] }> {
    return get(`/api/ladder/${market}`, signal);
  },

  duels(agentId?: number, signal?: AbortSignal): Promise<Duel[]> {
    const query = agentId ? `?agent_id=${agentId}` : "";
    return get<Duel[]>(`/api/duels${query}`, signal).then(list);
  },

  duel(id: string, signal?: AbortSignal): Promise<Duel> {
    return get<Duel>(`/api/duels/${id}`, signal);
  },

  /** The whole recording. Immutable once fought, so it caches forever. */
  duelReplay(id: string, signal?: AbortSignal): Promise<DuelReplay> {
    return get<DuelReplay>(`/api/duels/${id}/replay`, signal);
  },

  /**
   * Start a duel and wait for it.
   *
   * Synchronous on purpose: 250 daily bars is seconds, and waiting for an
   * answer is a better experience than polling for one.
   */
  challenge(body: {
    challenger_id: number;
    opponent_id?: number;
    market: Market;
    interference: boolean;
    auto_pair?: boolean;
  }): Promise<DuelFought> {
    return post<DuelFought>("/api/duels", body);
  },

  // --- authoring -----------------------------------------------------------

  /** Ask the model to write an agent from a description. */
  generateAgent(description: string): Promise<AuthoredAgent> {
    return post<AuthoredAgent>("/api/author/generate", { description });
  },

  /** Compile it, build the graph, and run one decision against the fixture. */
  /**
   * Edit an agent from a request in plain English, in conversation.
   *
   * The history goes with every call because the service holds no session:
   * "make it more aggressive" only means something next to what came before.
   */
  reviseAgent(code: string, message: string, history: BuildTurn[]): Promise<AuthoredAgent> {
    return post<AuthoredAgent>("/api/author/revise", {
      code,
      message,
      history: history.map((t) => ({ role: t.role, content: t.content })),
    });
  },

  validateAgent(code: string): Promise<AuthoredAgent> {
    return post<AuthoredAgent>("/api/author/validate", { code });
  },

  /** Just the shape, for the diagram. */
  agentGraph(code: string): Promise<GraphShape & { ok: boolean; error: string }> {
    return post<GraphShape & { ok: boolean; error: string }>("/api/author/graph", { code });
  },

  saveNewAgent(body: {
    name: string;
    code: string;
    description?: string;
    summary?: string;
    graph?: GraphShape;
  }): Promise<{ agent: SavedAgent; version: AgentVersion }> {
    return post("/api/author/agents", body);
  },

  saveAgentVersion(
    agentId: number,
    body: { code: string; description?: string; summary?: string; graph?: GraphShape },
  ): Promise<AgentVersion> {
    return post(`/api/author/agents/${agentId}/versions`, body);
  },

  agentVersions(agentId: number): Promise<AgentVersion[]> {
    return get<AgentVersion[]>(`/api/author/agents/${agentId}/versions`);
  },

  agentVersion(agentId: number, version: number): Promise<AgentVersion> {
    return get<AgentVersion>(`/api/author/agents/${agentId}/versions/${version}`);
  },

  restoreAgentVersion(agentId: number, version: number): Promise<AgentVersion> {
    return post(`/api/author/agents/${agentId}/versions/${version}/restore`, {});
  },

  myAgents(): Promise<SavedAgent[]> {
    return get<SavedAgent[]>("/api/me/agents");
  },

};

/**
 * A WebSocket that reconnects.
 *
 * Any long-lived socket will drop — a laptop sleeps, a proxy times out, the
 * server redeploys. Reconnecting with capped exponential backoff (and a small
 * random offset, so a roomful of dashboards does not stampede one server) is
 * the difference between a dashboard that survives the day and one that
 * silently stops updating while still looking alive.
 */
export class ArenaSocket {
  private socket: WebSocket | null = null;
  private handlers = new Map<string, Set<(message: WsMessage) => void>>();
  private statusHandlers = new Set<(connected: boolean) => void>();
  private backoff = 1000;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private closed = false;

  constructor(private readonly url = defaultSocketUrl()) {}

  connect(): void {
    if (this.closed) return;
    try {
      const socket = new WebSocket(this.url);
      this.socket = socket;

      socket.onopen = () => {
        this.backoff = 1000;
        this.emitStatus(true);
      };

      socket.onmessage = (event) => {
        let message: WsMessage;
        try {
          message = JSON.parse(event.data as string) as WsMessage;
        } catch {
          return;
        }
        // Exact topic first, then the family: a subscriber to "prices" hears
        // every "prices:BTC-USD" without naming each symbol.
        this.dispatch(message.topic, message);
        const colon = message.topic.indexOf(":");
        if (colon > 0) this.dispatch(message.topic.slice(0, colon), message);
      };

      socket.onerror = () => {
        // onclose always follows; reconnecting here as well would open two.
      };

      socket.onclose = () => {
        this.emitStatus(false);
        this.scheduleReconnect();
      };
    } catch {
      this.scheduleReconnect();
    }
  }

  private scheduleReconnect(): void {
    if (this.closed || this.timer) return;
    const jitter = Math.random() * 400;
    this.timer = setTimeout(() => {
      this.timer = null;
      this.connect();
    }, this.backoff + jitter);
    this.backoff = Math.min(this.backoff * 2, 20_000);
  }

  private dispatch(topic: string, message: WsMessage): void {
    const set = this.handlers.get(topic);
    if (!set) return;
    for (const handler of set) {
      try {
        handler(message);
      } catch (error) {
        // One bad subscriber must not take down the socket for the others.
        console.error("websocket subscriber threw", error);
      }
    }
  }

  private emitStatus(connected: boolean): void {
    for (const handler of this.statusHandlers) handler(connected);
  }

  on<T>(topic: string, handler: (message: WsMessage<T>) => void): () => void {
    let set = this.handlers.get(topic);
    if (!set) {
      set = new Set();
      this.handlers.set(topic, set);
    }
    set.add(handler as (message: WsMessage) => void);
    return () => {
      set!.delete(handler as (message: WsMessage) => void);
    };
  }

  onStatus(handler: (connected: boolean) => void): () => void {
    this.statusHandlers.add(handler);
    return () => {
      this.statusHandlers.delete(handler);
    };
  }

  get connected(): boolean {
    return this.socket?.readyState === WebSocket.OPEN;
  }

  close(): void {
    this.closed = true;
    if (this.timer) clearTimeout(this.timer);
    this.socket?.close();
  }
}

function defaultSocketUrl(): string {
  if (typeof window === "undefined") return "ws://127.0.0.1:8080/ws";
  const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${protocol}//${window.location.host}/ws`;
}
