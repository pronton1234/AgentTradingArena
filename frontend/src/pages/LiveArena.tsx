/**
 * The live terminal.
 *
 * One chart, every market, real bars. Scroll to zoom, drag to pan, and the
 * crosshair reads out the bar under the pointer — so "what was BTC doing last
 * March" and "what is it doing now" are the same gesture rather than two
 * different pages.
 *
 * What replaced what: the old chart accumulated live ticks in the browser and
 * drew a line through them. It had no history, nothing to hover, and it
 * started empty on every reload. It looked like a chart and behaved like a
 * log.
 *
 * The agents' trades are drawn on the bars they happened in, and clicking one
 * opens the exact market snapshot that agent saw at that moment. That is the
 * point of the whole site: not "an AI traded", but here is what it knew and
 * here is what it decided.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { CandleChart, type TradeMarker } from "../components/CandleChart";
import { ChartControls, contractAgeDays, describeAge } from "../components/ChartControls";
import { EventMarketPanel } from "../components/EventMarketPanel";
import { MarketSwitcher, type MarketTab } from "../components/MarketSwitcher";
import { InstrumentSearch, useSearchHotkey } from "../components/InstrumentSearch";
import { ReasoningFeed } from "../components/ReasoningFeed";
import { RunPanel, type RunConfig } from "../components/RunPanel";
import { TickerTape } from "../components/TickerTape";
import { AgentXray } from "../components/AgentXray";
import { ArenaSocket, api } from "../api/client";
import { applyLivePrice, type Candle } from "../lib/candles";
import { money, percent, probability } from "../lib/format";
import type {
  ArenaSnapshot, BacktestResult, CandleInterval, CandleSet, Fill,
  LeaderboardRow, Match, ReasoningEvent, Tick,
} from "../api/types";

const MAX_REASONING = 120;

/** Milliseconds one bar covers, for merging the live price into it. */
const INTERVAL_MS: Record<CandleInterval, number> = {
  "1m": 60_000, "5m": 300_000, "15m": 900_000,
  "1h": 3_600_000, "6h": 21_600_000, "1d": 86_400_000,
};

export function LiveArena() {
  const [snapshot, setSnapshot] = useState<ArenaSnapshot | null>(null);
  const [leaderboard, setLeaderboard] = useState<LeaderboardRow[]>([]);
  const [reasoning, setReasoning] = useState<ReasoningEvent[]>([]);
  const [fills, setFills] = useState<Fill[]>([]);
  const [quotes, setQuotes] = useState<Record<string, Tick>>({});
  const [connected, setConnected] = useState(false);

  // Something is always on screen. A terminal that opens empty and waits to be
  // told what to look at is a worse first impression than one that opens on
  // the most-traded instrument there is.
  const [symbol, setSymbol] = useState<string | null>("BTC-USD");
  const [interval, setInterval] = useState<CandleInterval>("5m");
  const [range, setRange] = useState("5d");
  const [candles, setCandles] = useState<CandleSet | null>(null);
  const [loadingBars, setLoadingBars] = useState(false);
  const [barsError, setBarsError] = useState<string | null>(null);

  // Open on a wide screen, closed on a phone: the chart is what people come
  // for, and a feed that covers it is a feed in the way.
  // What the user has added, beyond whatever the arena happens to follow.
  const [watchlist, setWatchlist] = useState<Match[]>([]);
  const [searchOpen, setSearchOpen] = useState(false);
  useSearchHotkey(() => setSearchOpen(true));

  // A run the user asked for: agents, over a window, on this instrument. Null
  // until they press the button — the page starts with nothing running, which
  // is the point.
  const [run, setRun] = useState<{ id: string; status: string } | null>(null);
  const [runResult, setRunResult] = useState<BacktestResult | null>(null);
  const [runError, setRunError] = useState<string | null>(null);

  const [reasoningOpen, setReasoningOpen] = useState(
    () => typeof window === "undefined" || window.innerWidth > 900,
  );
  const [xray, setXray] = useState<{ fill: Fill; event?: ReasoningEvent } | null>(null);

  // --- initial load --------------------------------------------------------
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const [snap, board, events, recent] = await Promise.all([
          api.arena(), api.leaderboard(), api.reasoning(MAX_REASONING), api.arenaFills(400),
        ]);
        if (cancelled) return;
        setSnapshot(snap);
        setLeaderboard(board);
        setReasoning(events);
        setFills(recent);
        if (snap.instruments?.length) setSymbol((s) => s ?? snap.instruments![0]!.symbol);
      } catch {
        // No live session, or the arena is not enabled. The terminal works
        // regardless — bars, search and runs need none of it.
        if (!cancelled) setSnapshot(null);
      }
    })();
    return () => { cancelled = true; };
  }, []);

  // --- bars ----------------------------------------------------------------
  //
  // Refetched whenever the symbol, resolution or range changes. Not on every
  // tick: a closed bar never changes, and the live price is merged into the
  // forming one client-side.
  useEffect(() => {
    if (!symbol) return;
    const abort = new AbortController();
    setLoadingBars(true);
    setBarsError(null);

    const known = watchlist.find((w) => w.symbol === symbol);
    api.candles(symbol, interval, range, abort.signal, known?.class)
      .then((set) => {
        if (abort.signal.aborted) return;
        setCandles(set);
        // The chart carries its bar width across a market switch, and not every
        // venue serves every width — Kalshi has no 5m. The server answers with
        // the nearest one it does serve and says which; following that keeps
        // the buttons honest instead of leaving one highlighted that the
        // response did not use.
        if (set.interval !== interval) setInterval(set.interval);
      })
      .catch((e) => {
        if (abort.signal.aborted) return;
        setCandles(null);
        setBarsError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => { if (!abort.signal.aborted) setLoadingBars(false); });

    return () => abort.abort();
  }, [symbol, interval, range, watchlist]);

  // Keep the newest bars fresh while the page is open.
  useEffect(() => {
    if (!symbol) return;
    const every = interval === "1m" ? 30_000 : interval === "5m" ? 60_000 : 300_000;
    const timer = window.setInterval(() => {
      api.candles(symbol, interval, range).then(setCandles).catch(() => {});
    }, every);
    return () => window.clearInterval(timer);
  }, [symbol, interval, range]);

  // --- live socket ---------------------------------------------------------
  useEffect(() => {
    const socket = new ArenaSocket();
    const off = [
      socket.onStatus(setConnected),
      socket.on<Tick>("prices", (m) => {
        setQuotes((prev) => ({ ...prev, [m.data.symbol]: m.data }));
      }),
      socket.on<ReasoningEvent>("reasoning", (m) => {
        setReasoning((prev) => [m.data, ...prev].slice(0, MAX_REASONING));
      }),
      socket.on<Fill>("fills", (m) => {
        setFills((prev) => [...prev, m.data].slice(-400));
      }),
      socket.on<LeaderboardRow[]>("leaderboard", (m) => setLeaderboard(m.data)),
      socket.on<ArenaSnapshot>("snapshot", (m) => setSnapshot(m.data)),
    ];
    // Handlers first, then connect: a message that arrives between opening the
    // socket and registering a subscriber would otherwise be dropped.
    socket.connect();
    return () => { off.forEach((fn) => fn()); socket.close(); };
  }, []);

  // --- derived -------------------------------------------------------------

  const livePrice = symbol ? priceOf(quotes[symbol]) : 0;

  // The last bar from the API closed when the provider answered. A tick since
  // then belongs in that bar, not in a new one.
  const bars: Candle[] = useMemo(() => {
    if (!candles) return [];
    if (!livePrice) return candles.bars;
    return applyLivePrice(candles.bars, livePrice, INTERVAL_MS[interval], Date.now());
  }, [candles, livePrice, interval]);

  // Sparklines come from the market, not from the arena's own tick history.
  //
  // The arena accumulates a couple of points a minute, so a session that
  // started ten minutes ago produces a flat line and a 0.00% change on every
  // tab — which is exactly the uninformative thing the sparklines exist to
  // fix. A day of real bars says something whether the arena has been running
  // for ten minutes or a week.
  const [tabBars, setTabBars] = useState<Record<string, number[]>>({});
  const symbols = useMemo(
    () => {
      const all = [
        ...(snapshot?.instruments ?? []).map((i) => i.symbol),
        ...watchlist.map((w) => w.symbol),
      ];
      if (symbol && !all.includes(symbol)) all.push(symbol);
      return all.join(",");
    },
    [snapshot, watchlist, symbol],
  );

  useEffect(() => {
    if (!symbols) return;
    const abort = new AbortController();
    for (const sym of symbols.split(",")) {
      api.candles(sym, "5m", "1d", abort.signal)
        .then((set) => {
          if (abort.signal.aborted) return;
          setTabBars((prev) => ({ ...prev, [sym]: set.bars.map((b) => b.c).slice(-48) }));
        })
        // A market with no history at this resolution simply carries no
        // sparkline. Not worth an error in a tab strip.
        .catch(() => {});
    }
    return () => abort.abort();
  }, [symbols]);

  const tabs: MarketTab[] = useMemo(() => {
    const arena = (snapshot?.instruments ?? []).map((i) => ({
      symbol: i.symbol, class: i.class, is_open: i.is_open, last: i.last,
      history: i.history,
    }));
    // Anything searched for sits alongside whatever the arena follows, and
    // never twice. The instrument currently on screen is always among them —
    // with no arena running and nothing searched yet, it would otherwise be
    // charted with no tab and no header, which reads as a broken page.
    const wanted = [...watchlist.map((w) => ({ symbol: w.symbol, class: w.class }))];
    if (symbol && !wanted.some((w) => w.symbol === symbol)) {
      wanted.unshift({ symbol, class: symbol.includes("-") ? "crypto" : "equity" });
    }
    const extra = wanted
      .filter((w) => !arena.some((a) => a.symbol === w.symbol))
      .map((w) => ({ symbol: w.symbol, class: w.class, is_open: true, last: 0, history: [] }));
    return [...arena, ...extra].map((inst) => {
      const tick = quotes[inst.symbol];
      const closes = tabBars[inst.symbol] ?? (inst.history ?? []).map((b) => b.close).slice(-40);
      const last = priceOf(tick) || inst.last || closes[closes.length - 1] || 0;
      const first = closes[0];
      return {
        symbol: inst.symbol,
        label: inst.symbol,
        class: inst.class,
        history: closes,
        change: first && first > 0 && last > 0 ? last / first - 1 : 0,
        last,
        open: inst.is_open,
      };
    });
  }, [snapshot, quotes, tabBars, watchlist, symbol]);


  // --- running agents on demand -------------------------------------------

  const runFills: Fill[] = useMemo(() => {
    if (!runResult) return [];
    return runResult.agents.flatMap((a) =>
      a.fills.map((f) => ({ ...f, agent_id: a.agent_id })),
    );
  }, [runResult]);

  const runReasoning: ReasoningEvent[] = useMemo(() => {
    if (!runResult) return [];
    return runResult.agents
      .flatMap((a) => a.reasoning)
      .sort((a, b) => b.ts - a.ts)
      .slice(0, 400);
  }, [runResult]);


  const startRun = useCallback(async (config: RunConfig) => {
    if (!symbol) return;
    setRunError(null);
    setRunResult(null);

    // Move the chart to the window that is about to be traded. Leaving it on
    // five-minute bars of this week while the agents trade a year of daily
    // ones puts every marker outside the visible range — the run looks like it
    // did nothing.
    setInterval(config.interval === "1d" ? "1d" : "1h");
    setRange(config.chartRange);
    try {
      const session = await api.submitBacktest({
        symbols: [symbol],
        interval: config.interval,
        from: config.from,
        to: config.to,
        starting_cash: 100_000,
        agents: config.strategies.map((strategy) => ({ name: strategy, strategy })),
        // No model calls: a five-year daily run is over a thousand decisions
        // per agent, and the deterministic core is what is being shown here.
        llm_every_n: 0,
      });
      setRun({ id: session.id, status: session.status });
    } catch (e) {
      setRunError(e instanceof Error ? e.message : String(e));
    }
  }, [symbol]);

  // Poll until it finishes. Runs are seconds, so polling beats a socket for
  // something this short-lived.
  useEffect(() => {
    if (!run || run.status === "done" || run.status === "failed") return;
    const timer = window.setInterval(async () => {
      try {
        const session = await api.backtest(run.id);
        setRun({ id: session.id, status: session.status });
        if (session.status === "done") {
          setRunResult(await api.backtestResult(run.id));
        } else if (session.status === "failed") {
          setRunError(session.error || "the run failed");
        }
      } catch {
        /* keep polling; a blip should not abandon a finished run */
      }
    }, 1200);
    return () => window.clearInterval(timer);
  }, [run]);

  const clearRun = useCallback(() => {
    setRun(null);
    setRunResult(null);
    setRunError(null);
  }, []);

  // A run replaces what the chart and the feed show. Without one, the page
  // shows the live arena; with one, it shows what those agents did over the
  // window that was asked for.
  const markers: TradeMarker[] = useMemo(() => {
    if (!symbol) return [];
    const source = runResult ? runFills : fills;
    return source
      .filter((f) => f.symbol === symbol)
      .map((f) => {
        const id = f.agent_id ?? 0;
        return {
          ts: f.ts,
          price: f.price,
          side: (f.side === "buy" ? "buy" : "sell") as "buy" | "sell",
          agentId: id,
          agentName: nameOf(id, leaderboard),
          colour: agentColour(id),
          detail: f,
        };
      });
  }, [fills, runFills, runResult, symbol, leaderboard]);

  const openXray = useCallback((marker: TradeMarker) => {
    const fill = marker.detail as Fill;
    // The reasoning the agent published closest to the moment it traded.
    const pool = runResult ? runReasoning : reasoning;
    const event = pool
      .filter((e) => e.agent_id === (fill.agent_id ?? 0) && e.ts <= fill.ts + 1e9)
      .sort((a, b) => Math.abs(a.ts - fill.ts) - Math.abs(b.ts - fill.ts))[0];
    setXray({ fill, event });
  }, [reasoning, runReasoning, runResult]);


  const activeTab = tabs.find((t) => t.symbol === symbol);
  const activeClass =
    watchlist.find((w) => w.symbol === symbol)?.class ??
    snapshot?.instruments?.find((i) => i.symbol === symbol)?.class ??
    "crypto";

  // Adding from the tape: the tape only carries majors, so their class can be
  // inferred rather than searched for.
  const addSymbol = (sym: string) => {
    setWatchlist((prev) =>
      prev.some((w) => w.symbol === sym)
        ? prev
        : [...prev, {
            symbol: sym,
            name: sym,
            class: sym.includes("-") ? "crypto" : "equity",
            venue: sym.includes("-") ? "COINBASE" : "",
            chartable: true,
          }],
    );
    setSymbol(sym);
    clearRun();
  };

  return (
    <div style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
      <TickerTape onPick={addSymbol} />

      <div style={{ display: "flex", alignItems: "stretch", borderBottom: "1px solid var(--rule)" }}>
        <button
          onClick={() => setSearchOpen(true)}
          title="Search every market  (⌘K)"
          style={{
            display: "flex",
            alignItems: "center",
            gap: 7,
            padding: "0 14px",
            flexShrink: 0,
            color: "var(--ink-dim)",
            fontSize: 12,
            borderRight: "1px solid var(--rule)",
          }}
        >
          <span style={{ fontSize: 13 }}>⌕</span>
          <span>Search</span>
          <kbd
            style={{
              fontFamily: "var(--mono)",
              fontSize: 9.5,
              color: "var(--ink-faint)",
              border: "1px solid var(--rule)",
              borderRadius: 3,
              padding: "1px 4px",
            }}
          >
            ⌘K
          </kbd>
        </button>
        <div style={{ minWidth: 0, flex: 1 }}>
          <MarketSwitcher tabs={tabs} active={symbol ?? ""} onSelect={setSymbol} />
        </div>
      </div>

      <div className="terminal-body">
        <main style={{ flex: 1, minWidth: 0, overflow: "auto" }}>
          {/* A prediction market gets its own frame. The terminal below is
              built around an instrument with a price — ticker, candles, bar
              width, run-an-agent — and a Kalshi contract is a question with
              outcomes. Squeezing one into the other loses the question, the
              other answers, and the rules that settle it. */}
          {activeClass === "event" && symbol ? (
            <EventMarketPanel
              ticker={symbol}
              candles={candles}
              bars={bars}
              loadingBars={loadingBars}
              barsError={barsError}
              interval={interval}
              range={range}
              onInterval={setInterval}
              onRange={setRange}
              onPick={(next, label) => {
                // Register it as an event before switching, or the page cannot
                // tell what it is and falls back to the stock terminal.
                setWatchlist((prev) =>
                  prev.some((w) => w.symbol === next)
                    ? prev
                    : [
                        ...prev,
                        {
                          symbol: next,
                          name: label,
                          class: "event",
                          venue: "KALSHI",
                          chartable: true,
                        },
                      ],
                );
                setSymbol(next);
                clearRun();
              }}
            />
          ) : (
          <>
          <Header
            tab={activeTab}
            live={livePrice}
            source={candles?.source}
            fallbackPrice={bars.length > 0 ? bars[bars.length - 1]!.c : 0}
            assetClass={candles?.class}
          />

          <RunPanel
            symbol={symbol ?? ""}
            chartable={activeClass !== "event"}
            running={!!run && run.status !== "done" && run.status !== "failed"}
            hasResult={!!runResult}
            onRun={startRun}
            onClear={clearRun}
          />

          {runError && <Note tone="bad">{runError}</Note>}
          {runResult && <RunSummary result={runResult} />}

          <ChartControls
            interval={interval}
            range={range}
            available={candles?.available ?? []}
            openedAt={candles?.opened_at}
            onInterval={setInterval}
            onRange={setRange}
          />

          {candles?.truncated && (
            <Note>
              {candles.opened_at
                ? `This contract listed ${describeAge(contractAgeDays(candles.opened_at) ?? 0)} ago — showing its whole life.`
                : `Only ${shallowestReach(candles)} of ${interval} history exists for this market — showing everything there is.`}
            </Note>
          )}
          {barsError && <Note tone="bad">{barsError}</Note>}

          <CandleChart
            bars={bars}
            markers={markers}
            onMarkerClick={openXray}
            loading={loadingBars}
            height={430}
            assetClass={candles?.class}
          />
          </>
          )}

          <Standings rows={leaderboard} />
        </main>

        <ReasoningPanel
          open={reasoningOpen}
          onToggle={() => setReasoningOpen((v) => !v)}
          events={runResult ? runReasoning : reasoning}
          live={connected && !runResult}
          replaying={!!runResult}
        />
      </div>

      {xray && <AgentXray fill={xray.fill} event={xray.event} onClose={() => setXray(null)} />}
      <InstrumentSearch
        open={searchOpen}
        onClose={() => setSearchOpen(false)}
        onPick={(match) => {
          setWatchlist((prev) =>
            prev.some((w) => w.symbol === match.symbol) ? prev : [...prev, match],
          );
          setSymbol(match.symbol);
          clearRun();
        }}
      />
    </div>
  );
}

// --- pieces ----------------------------------------------------------------

function Header({
  tab, live, source, fallbackPrice, assetClass,
}: {
  tab?: MarketTab;
  live: number;
  source?: string;
  /** The last close, for an instrument with no live quote. */
  fallbackPrice: number;
  /** Decides whether this number is a price or a probability. */
  assetClass?: string;
}) {
  if (!tab) return null;
  const price = live || tab.last || fallbackPrice;
  const up = tab.change >= 0;
  return (
    <div
      style={{
        display: "flex",
        alignItems: "baseline",
        gap: 14,
        padding: "12px 14px 8px",
        flexWrap: "wrap",
      }}
    >
      <h1 className="serif" style={{ fontSize: 23, margin: 0 }}>{tab.symbol}</h1>
      <span className="num" style={{ fontSize: 21, color: "var(--ink)" }}>
        {/* An event contract's "price" is its probability. Showing $0.2150
            next to an axis reading 21.5% invites somebody to think they are
            two different numbers. */}
        {assetClass === "event" ? probability(price) : money(price, price < 10 ? 4 : 2)}
      </span>
      <span className="num" style={{ fontSize: 13, color: up ? "var(--green)" : "var(--red)" }}>
        {percent(tab.change, 2, true)}
      </span>
      <span style={{ flex: 1 }} />
      {source && (
        <span className="label" style={{ color: "var(--ink-faint)", fontSize: 9.5 }}>
          bars via {source}
        </span>
      )}
    </div>
  );
}

function Standings({ rows }: { rows: LeaderboardRow[] }) {
  if (rows.length === 0) return null;
  return (
    <div style={{ padding: "14px", borderTop: "1px solid var(--rule)" }}>
      <h2 className="label" style={{ color: "var(--ink-label)", margin: "0 0 9px" }}>
        Standings · each started with $100,000
      </h2>
      <div style={{ display: "flex", flexDirection: "column", gap: 1 }}>
        {rows.map((row) => {
          const up = row.return_frac >= 0;
          return (
            <div
              key={row.agent_id}
              style={{
                display: "flex",
                alignItems: "center",
                gap: 12,
                padding: "8px 11px",
                background: "var(--ground-raised)",
                borderLeft: `2px solid ${agentColour(row.agent_id)}`,
                fontSize: 12.5,
                flexWrap: "wrap",
              }}
            >
              <span style={{ color: "var(--ink)", flex: "1 1 130px", minWidth: 0 }}>
                {row.agent_name}
              </span>
              <span className="num" style={{ color: "var(--ink-dim)", fontSize: 11.5 }}>
                {row.num_trades} trades
              </span>
              <span className="num" style={{ color: "var(--ink)", minWidth: 88, textAlign: "right" }}>
                {money(row.equity, 0)}
              </span>
              <span
                className="num"
                style={{ color: up ? "var(--green)" : "var(--red)", minWidth: 62, textAlign: "right" }}
              >
                {percent(row.return_frac, 2, true)}
              </span>
            </div>
          );
        })}
      </div>
    </div>
  );
}

/** The reasoning feed, collapsible so the chart can have the room. */
function ReasoningPanel({
  open, onToggle, events, live, replaying,
}: {
  open: boolean;
  onToggle: () => void;
  events: ReasoningEvent[];
  live: boolean;
  /** True when showing a finished run rather than the live arena. */
  replaying?: boolean;
}) {
  return (
    <aside className="terminal-panel" style={{ width: open ? 356 : 40 }}>
      <button
        onClick={onToggle}
        aria-expanded={open}
        title={open ? "Hide the reasoning feed" : "Show the reasoning feed"}
        style={{
          display: "flex",
          alignItems: "center",
          gap: 8,
          padding: "10px 12px",
          borderBottom: open ? "1px solid var(--rule-soft)" : "none",
          width: "100%",
        }}
      >
        <span style={{ color: "var(--ink-dim)", fontSize: 12 }}>{open ? "›" : "‹"}</span>
        {open && (
          <>
            <span className="label" style={{ color: "var(--ink-label)" }}>Why they traded</span>
            <span style={{ flex: 1 }} />
            <span
              className="label"
              style={{
                color: replaying ? "var(--amber)" : live ? "var(--green)" : "var(--ink-faint)",
                fontSize: 9.5,
              }}
            >
              {replaying ? "your run" : live ? "live" : "offline"}
            </span>
          </>
        )}
      </button>

      {open ? (
        <div style={{ flex: 1, overflow: "auto", padding: "0 12px" }}>
          {events.length === 0 ? (
            <div style={{ padding: "20px 2px", color: "var(--ink-faint)", fontSize: 12.5, lineHeight: 1.65 }}>
              Nothing here yet. Pick a market, choose who trades it and press{" "}
              <strong style={{ color: "var(--ink-dim)" }}>Run</strong> — every decision they make,
              and why, shows up here.
            </div>
          ) : (
            <ReasoningFeed events={events} />
          )}
        </div>
      ) : (
        <div
          className="terminal-panel-spine"
          style={{
            flex: 1,
            display: "grid",
            placeItems: "center",
            writingMode: "vertical-rl",
            color: "var(--ink-faint)",
            fontSize: 10,
            letterSpacing: "0.1em",
            textTransform: "uppercase",
          }}
        >
          Why they traded
        </div>
      )}
    </aside>
  );
}

/** How the agents did over the window that was run. */
function RunSummary({ result }: { result: BacktestResult }) {
  const baseline = result.baseline?.metrics?.total_return ?? 0;
  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 14,
        padding: "8px 14px",
        borderBottom: "1px solid var(--rule-soft)",
        flexWrap: "wrap",
        fontSize: 12,
      }}
    >
      <span className="label" style={{ color: "var(--ink-faint)", fontSize: 9.5 }}>
        {result.bars} bars
      </span>
      {result.agents.map((a) => {
        const up = a.metrics.total_return >= 0;
        return (
          <span key={a.agent_id} style={{ display: "flex", alignItems: "center", gap: 6 }}>
            <span style={{ color: agentColour(a.agent_id) }}>{a.agent_name}</span>
            <span className="num" style={{ color: up ? "var(--green)" : "var(--red)" }}>
              {percent(a.metrics.total_return, 1, true)}
            </span>
            <span className="num" style={{ color: "var(--ink-faint)", fontSize: 11 }}>
              {a.fills.length} trades
            </span>
          </span>
        );
      })}
      <span style={{ flex: 1 }} />
      <span style={{ color: "var(--ink-faint)" }}>
        buy and hold {percent(baseline, 1, true)}
      </span>
    </div>
  );
}

function Note({ children, tone }: { children: React.ReactNode; tone?: "bad" }) {
  return (
    <div
      style={{
        margin: "0 14px 6px",
        padding: "6px 10px",
        borderRadius: 3,
        fontSize: 11.5,
        background: tone === "bad" ? "var(--red-wash)" : "var(--neutral-wash)",
        color: tone === "bad" ? "var(--red)" : "var(--ink-dim)",
      }}
    >
      {children}
    </div>
  );
}


// --- helpers ---------------------------------------------------------------

function priceOf(tick?: Tick): number {
  if (!tick) return 0;
  if (tick.last > 0) return tick.last;
  const mid = (tick.bid + tick.ask) / 2;
  return mid > 0 ? mid : 0;
}


function shallowestReach(set: CandleSet): string {
  const reach = set.available.find((a) => a.interval === set.interval);
  if (!reach || reach.max_days === 0) return "limited history";
  return reach.max_days >= 365
    ? `${Math.round(reach.max_days / 365)} years`
    : `${reach.max_days} days`;
}


/** Shown in place of the terminal when there is nothing to show. */
export function Notice({ title, body }: { title: string; body: string }) {
  return (
    <div
      style={{
        flexGrow: 1,
        display: "flex",
        flexDirection: "column",
        alignItems: "center",
        justifyContent: "center",
        gap: 10,
        padding: 40,
        textAlign: "center",
      }}
    >
      <div className="serif" style={{ fontSize: 22 }}>{title}</div>
      <div style={{ fontSize: 13, color: "var(--ink-dim)", maxWidth: 460, lineHeight: 1.6 }}>
        {body}
      </div>
    </div>
  );
}

/**
 * A stable colour per agent.
 *
 * By id rather than by strategy: two agents can share a strategy, and on a
 * chart the thing you need to tell apart is who traded, not what kind of thing
 * they are.
 */
const AGENT_COLOURS = [
  "var(--amber)", "var(--blue)", "var(--violet)",
  "var(--green-bright)", "var(--red-bright)",
];

function agentColour(id: number): string {
  return AGENT_COLOURS[Math.abs(id) % AGENT_COLOURS.length]!;
}

function nameOf(id: number, rows: LeaderboardRow[]): string {
  return rows.find((r) => r.agent_id === id)?.agent_name ?? `agent ${id}`;
}
