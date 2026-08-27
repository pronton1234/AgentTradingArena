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
import { ChartControls } from "../components/ChartControls";
import { Framing } from "../components/Framing";
import { MarketSwitcher, type MarketTab } from "../components/MarketSwitcher";
import { ReasoningFeed } from "../components/ReasoningFeed";
import { AgentXray } from "../components/AgentXray";
import { ArenaSocket, api } from "../api/client";
import { applyLivePrice, type Candle } from "../lib/candles";
import { money, percent } from "../lib/format";
import type {
  ArenaSnapshot, CandleInterval, CandleSet, Fill,
  LeaderboardRow, ReasoningEvent, Tick,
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
  const [error, setError] = useState<string | null>(null);

  const [symbol, setSymbol] = useState<string | null>(null);
  const [interval, setInterval] = useState<CandleInterval>("5m");
  const [range, setRange] = useState("5d");
  const [candles, setCandles] = useState<CandleSet | null>(null);
  const [loadingBars, setLoadingBars] = useState(false);
  const [barsError, setBarsError] = useState<string | null>(null);

  // Open on a wide screen, closed on a phone: the chart is what people come
  // for, and a feed that covers it is a feed in the way.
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
      } catch (e) {
        if (!cancelled) setError(e instanceof Error ? e.message : String(e));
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

    api.candles(symbol, interval, range, abort.signal)
      .then((set) => { if (!abort.signal.aborted) setCandles(set); })
      .catch((e) => {
        if (abort.signal.aborted) return;
        setCandles(null);
        setBarsError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => { if (!abort.signal.aborted) setLoadingBars(false); });

    return () => abort.abort();
  }, [symbol, interval, range]);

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
    () => (snapshot?.instruments ?? []).map((i) => i.symbol).join(","),
    [snapshot],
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
        // Prediction markets have no bars, and that is not an error worth
        // showing — the tab simply carries no sparkline.
        .catch(() => {});
    }
    return () => abort.abort();
  }, [symbols]);

  const tabs: MarketTab[] = useMemo(() => {
    const instruments = snapshot?.instruments ?? [];
    return instruments.map((inst) => {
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
  }, [snapshot, quotes, tabBars]);

  const markers: TradeMarker[] = useMemo(() => {
    if (!symbol) return [];
    return fills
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
  }, [fills, symbol, leaderboard]);

  const openXray = useCallback((marker: TradeMarker) => {
    const fill = marker.detail as Fill;
    // The reasoning the agent published closest to the moment it traded.
    const event = reasoning
      .filter((e) => e.agent_id === (fill.agent_id ?? 0) && e.ts <= fill.ts + 1e9)
      .sort((a, b) => Math.abs(a.ts - fill.ts) - Math.abs(b.ts - fill.ts))[0];
    setXray({ fill, event });
  }, [reasoning]);

  if (error) {
    return <Centred>Could not reach the arena: {error}</Centred>;
  }
  if (!snapshot) {
    return <Centred>Connecting…</Centred>;
  }
  if (!snapshot.session_id) {
    return (
      <Notice
        title="No live session is running"
        body="The arena runs continuously when it is enabled. Backtests, duels and the ladder all work without it."
      />
    );
  }

  const activeTab = tabs.find((t) => t.symbol === symbol);

  return (
    <div style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
      <Framing
        agentCount={leaderboard.length || 3}
        venues={venuesOf(snapshot)}
        live={connected}
      />

      <MarketSwitcher tabs={tabs} active={symbol ?? ""} onSelect={setSymbol} />

      <div className="terminal-body">
        <main style={{ flex: 1, minWidth: 0, overflow: "auto" }}>
          <Header tab={activeTab} live={livePrice} source={candles?.source} />

          <ChartControls
            interval={interval}
            range={range}
            available={candles?.available ?? []}
            onInterval={setInterval}
            onRange={setRange}
          />

          {candles?.truncated && (
            <Note>
              Only {shallowestReach(candles)} of {interval} history exists for this market — showing
              everything there is.
            </Note>
          )}
          {barsError && <Note tone="bad">{barsError}</Note>}

          <CandleChart
            bars={bars}
            markers={markers}
            onMarkerClick={openXray}
            loading={loadingBars}
            height={430}
          />

          <Standings rows={leaderboard} />
        </main>

        <ReasoningPanel
          open={reasoningOpen}
          onToggle={() => setReasoningOpen((v) => !v)}
          events={reasoning}
          live={connected}
        />
      </div>

      {xray && <AgentXray fill={xray.fill} event={xray.event} onClose={() => setXray(null)} />}
    </div>
  );
}

// --- pieces ----------------------------------------------------------------

function Header({ tab, live, source }: { tab?: MarketTab; live: number; source?: string }) {
  if (!tab) return null;
  const price = live || tab.last;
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
        {money(price, price < 10 ? 4 : 2)}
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
  open, onToggle, events, live,
}: {
  open: boolean;
  onToggle: () => void;
  events: ReasoningEvent[];
  live: boolean;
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
              style={{ color: live ? "var(--green)" : "var(--ink-faint)", fontSize: 9.5 }}
            >
              {live ? "live" : "offline"}
            </span>
          </>
        )}
      </button>

      {open ? (
        <div style={{ flex: 1, overflow: "auto", padding: "0 12px" }}>
          <ReasoningFeed events={events} />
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

function Centred({ children }: { children: React.ReactNode }) {
  return (
    <div style={{ flex: 1, display: "grid", placeItems: "center", color: "var(--ink-faint)", fontSize: 13 }}>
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

function venuesOf(snapshot: ArenaSnapshot): string[] {
  const seen = new Set<string>();
  for (const inst of snapshot.instruments ?? []) if (inst.venue) seen.add(inst.venue);
  return [...seen];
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
