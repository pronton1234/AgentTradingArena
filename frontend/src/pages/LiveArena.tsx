/**
 * The live arena.
 *
 * Ordered by what a visitor needs first: who is winning, then why they traded,
 * then the market they traded in. The order book is real and interesting but it
 * is the most specialist thing on the page, so it sits last rather than first.
 *
 * Everything arrives over one WebSocket. REST paints the initial state, because
 * a viewer who opens the page between 30-second ticks should not watch an empty
 * screen for half a minute.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { api, ArenaSocket } from "../api/client";
import type {
  ArenaSnapshot,
  Book,
  Fill,
  InstrumentState,
  LeaderboardRow,
  ReasoningEvent,
  Tick,
} from "../api/types";
import { AgentCard } from "../components/AgentCard";
import { Chart, type Marker, type Series } from "../components/Chart";
import { Framing } from "../components/Framing";
import { OrderBook } from "../components/OrderBook";
import { ReasoningFeed } from "../components/ReasoningFeed";
import { TERMS, Tooltip } from "../components/Tooltip";
import { WarmingUp } from "../components/WarmingUp";
import { identityFor } from "../lib/agents";
import { clockTime, percent, price as fmtPrice } from "../lib/format";

const MAX_REASONING = 140;
const MAX_TICKS = 400;
/** The slowest signal any agent uses is a 30-bar average. */
const BARS_BEFORE_TRADING = 30;

export function LiveArena() {
  const [snapshot, setSnapshot] = useState<ArenaSnapshot | null>(null);
  const [leaderboard, setLeaderboard] = useState<LeaderboardRow[]>([]);
  const [reasoning, setReasoning] = useState<ReasoningEvent[]>([]);
  const [fills, setFills] = useState<Fill[]>([]);
  const [quotes, setQuotes] = useState<Record<string, Tick>>({});
  const [books, setBooks] = useState<Record<string, Book>>({});
  const [priceHistory, setPriceHistory] = useState<Record<string, { x: number; y: number }[]>>({});
  const [equityCurves, setEquityCurves] = useState<Record<number, number[]>>({});
  const [connected, setConnected] = useState(false);
  const [selectedSymbol, setSelectedSymbol] = useState<string | null>(null);
  const [selectedAgent, setSelectedAgent] = useState<number | undefined>();
  const [showBook, setShowBook] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // --- initial paint -------------------------------------------------------
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const [snap, board, events, recentFills] = await Promise.all([
          api.arena(),
          api.leaderboard(),
          api.reasoning(MAX_REASONING),
          api.arenaFills(150),
        ]);
        if (cancelled) return;
        setSnapshot(snap);
        setLeaderboard(board);
        setReasoning(events);
        setFills(recentFills);
        if (snap.instruments?.length) setSelectedSymbol((s) => s ?? snap.instruments![0]!.symbol);

        // Seed the chart from the engine's own bar history so it has a shape
        // immediately rather than drawing itself one tick at a time.
        const seeded: Record<string, { x: number; y: number }[]> = {};
        for (const inst of snap.instruments ?? []) {
          if (inst.history?.length) seeded[inst.symbol] = inst.history.map((b) => ({ x: b.ts, y: b.close }));
        }
        if (Object.keys(seeded).length) setPriceHistory(seeded);
      } catch (e) {
        if (!cancelled) setError(e instanceof Error ? e.message : String(e));
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  // --- live socket ---------------------------------------------------------
  useEffect(() => {
    const socket = new ArenaSocket();
    const off = [
      socket.onStatus(setConnected),
      socket.on<Tick>("prices", (m) => {
        const tick = m.data;
        setQuotes((prev) => ({ ...prev, [tick.symbol]: tick }));
        setPriceHistory((prev) => {
          const value = tick.last > 0 ? tick.last : (tick.bid + tick.ask) / 2;
          if (value <= 0) return prev;
          const series = prev[tick.symbol] ?? [];
          // Capped: a dashboard left open all day would otherwise accumulate
          // hundreds of thousands of points and stall.
          return { ...prev, [tick.symbol]: [...series, { x: tick.ts, y: value }].slice(-MAX_TICKS) };
        });
      }),
      socket.on<Book>("book", (m) => {
        const symbol = m.topic.slice(m.topic.indexOf(":") + 1);
        setBooks((prev) => ({ ...prev, [symbol]: m.data }));
      }),
      socket.on<ReasoningEvent>("reasoning", (m) => {
        setReasoning((prev) => [m.data, ...prev].slice(0, MAX_REASONING));
      }),
      socket.on<LeaderboardRow[]>("leaderboard", (m) => {
        if (Array.isArray(m.data)) setLeaderboard(m.data);
      }),
    ];
    socket.connect();
    return () => {
      for (const fn of off) fn();
      socket.close();
    };
  }, []);

  // --- slow poll for things that only change on the tick -------------------
  useEffect(() => {
    const id = window.setInterval(() => {
      api.arena().then(setSnapshot).catch(() => {});
      api.arenaFills(150).then(setFills).catch(() => {});
    }, 15_000);
    return () => window.clearInterval(id);
  }, []);

  // Equity histories power the sparkline on each agent card.
  useEffect(() => {
    const session = snapshot?.session_id;
    const ids = leaderboard.map((r) => r.agent_id);
    if (!session || ids.length === 0) return;

    let cancelled = false;
    const load = () => {
      Promise.all(
        ids.map((id) =>
          api
            .sessionEquity(session, id)
            .then((points) => [id, points.map((p) => p.equity)] as const)
            .catch(() => [id, [] as number[]] as const),
        ),
      ).then((pairs) => {
        if (cancelled) return;
        setEquityCurves(Object.fromEntries(pairs));
      });
    };
    load();
    const id = window.setInterval(load, 30_000);
    return () => {
      cancelled = true;
      window.clearInterval(id);
    };
  }, [snapshot?.session_id, leaderboard.length]);

  const instruments: InstrumentState[] = useMemo(() => {
    return (snapshot?.instruments ?? []).map((inst) => {
      const live = quotes[inst.symbol];
      if (!live) return inst;
      return {
        ...inst,
        bid: live.bid,
        ask: live.ask,
        last: live.last,
        mid: live.bid > 0 && live.ask > 0 ? (live.bid + live.ask) / 2 : live.last,
        is_open: live.is_open,
      };
    });
  }, [snapshot, quotes]);

  const active = instruments.find((i) => i.symbol === selectedSymbol) ?? instruments[0];

  const modelFor = useCallback(
    (agentId: number) => {
      const agent = snapshot?.agents?.find((a) => a.agent_id === agentId);
      if (!agent) return undefined;
      const event = reasoning.find((e) => e.agent_id === agentId && e.model);
      return event?.model;
    },
    [snapshot, reasoning],
  );

  const chartSeries: Series[] = useMemo(() => {
    if (!active) return [];
    const points = priceHistory[active.symbol] ?? [];
    return points.length > 1
      ? [{ key: active.symbol, label: active.symbol, color: "var(--amber)", points }]
      : [];
  }, [active, priceHistory]);

  const markers: Marker[] = useMemo(() => {
    if (!active) return [];
    return fills
      .filter((f) => f.symbol === active.symbol)
      .slice(0, 40)
      .map((f) => ({
        x: f.ts,
        y: f.price,
        kind: f.vs_agent ? ("agent" as const) : f.side === "buy" ? ("buy" as const) : ("sell" as const),
        title: `${f.side} ${f.qty} @ ${f.price}${f.vs_agent ? " — against another agent" : ""}`,
      }));
  }, [active, fills]);

  const agentPrices = useMemo(() => {
    const set = new Set<number>();
    for (const agent of snapshot?.agents ?? []) {
      for (const order of (agent.open_orders ?? []) as { symbol: string; price: number }[]) {
        if (order.symbol === active?.symbol) set.add(order.price);
      }
    }
    return set;
  }, [snapshot, active]);

  // Nobody has traded yet and the histories are short: that is warming up, not
  // a fault, and the page should say which.
  const barsCollected = active?.history?.length ?? 0;
  const anyTrades = leaderboard.some((r) => r.num_trades > 0) || fills.length > 0;
  const warming = !anyTrades && barsCollected < BARS_BEFORE_TRADING;

  if (error) return <Notice title="Cannot reach the platform" body={error} />;
  if (!snapshot) return <Notice title="Connecting" body="Loading the arena…" />;
  if (!snapshot.running) {
    return (
      <Notice
        title="No session running"
        body="Start the platform with ARENA_AUTOSTART=1 to open a live arena, or open a finished backtest to see how the agents did against years of history."
      />
    );
  }

  const venues = [...new Set(instruments.map((i) => i.venue).filter(Boolean))].slice(0, 3);

  return (
    <div style={{ display: "flex", flexDirection: "column", minHeight: 0, flexGrow: 1 }}>
      <Framing agentCount={leaderboard.length} venues={venues} live={connected} />

      {/* markets */}
      <div style={{ display: "flex", borderBottom: "1px solid var(--rule)", overflowX: "auto" }}>
        {instruments.map((inst) => {
          const isActive = inst.symbol === active?.symbol;
          const change = inst.technicals?.momentum;
          return (
            <button
              key={inst.symbol}
              onClick={() => setSelectedSymbol(inst.symbol)}
              style={{
                flex: "1 0 auto",
                minWidth: 178,
                textAlign: "left",
                padding: "12px 20px",
                borderRight: "1px solid var(--rule-soft)",
                background: isActive ? "var(--ground-raised)" : "transparent",
                boxShadow: isActive ? "inset 0 -2px 0 var(--amber)" : undefined,
              }}
            >
              <div style={{ display: "flex", alignItems: "baseline", gap: 8 }}>
                <span style={{ fontSize: 12.5, fontWeight: 600, color: inst.is_open ? "var(--ink)" : "var(--ink-dim)" }}>
                  {inst.symbol}
                </span>
                {!inst.is_open && (
                  <span style={{ fontSize: 9, letterSpacing: "0.1em", color: "var(--ink-faint)" }}>CLOSED</span>
                )}
              </div>
              <div style={{ display: "flex", alignItems: "baseline", gap: 9, marginTop: 4 }}>
                <span className="num" style={{ fontSize: 19, color: inst.is_open ? "var(--ink)" : "var(--ink-dim)" }}>
                  {inst.settlement === "binary" ? percent(inst.mid, 1) : fmtPrice(inst.mid)}
                </span>
                {change != null && (
                  <span className="num" style={{ fontSize: 11, color: change >= 0 ? "var(--green)" : "var(--red)" }}>
                    {percent(change, 2, true)}
                  </span>
                )}
              </div>
            </button>
          );
        })}
      </div>

      <div style={{ display: "grid", gridTemplateColumns: "minmax(0, 1fr) minmax(300px, 350px)", flexGrow: 1, minHeight: 0 }}>
        {/* ── left: standings, then the market ───────────────────────── */}
        <div style={{ borderRight: "1px solid var(--rule)", overflowY: "auto", minWidth: 0 }}>
          <div style={{ padding: "22px 24px 8px" }}>
            <SectionHead title="Standings" hint={`each started with $${(snapshot.starting_cash ?? 0).toLocaleString("en-US")}`} />
            {warming && (
              <div style={{ margin: "4px 0 18px" }}>
                <WarmingUp
                  barsCollected={barsCollected}
                  barsNeeded={BARS_BEFORE_TRADING}
                  intervalLabel={snapshot.tick_interval ?? "30s"}
                />
              </div>
            )}
            <div style={{ display: "flex", flexDirection: "column", gap: 2, marginTop: 4 }}>
              {leaderboard.map((row) => (
                <AgentCard
                  key={row.agent_id}
                  row={row}
                  equityCurve={equityCurves[row.agent_id]}
                  startingCash={snapshot.starting_cash ?? 100_000}
                  model={modelFor(row.agent_id)}
                  selected={selectedAgent === row.agent_id}
                  onSelect={() => setSelectedAgent((p) => (p === row.agent_id ? undefined : row.agent_id))}
                />
              ))}
            </div>
            {selectedAgent !== undefined && (
              <SelectedAgent
                snapshot={snapshot}
                agentId={selectedAgent}
                onClear={() => setSelectedAgent(undefined)}
              />
            )}
          </div>

          <div style={{ padding: "18px 24px 8px", borderTop: "1px solid var(--rule)", marginTop: 18 }}>
            <SectionHead
              title={active?.symbol ?? "Market"}
              hint="every trade an agent makes is marked on the line"
            />
            <ChartLegend />
            <Chart
              series={chartSeries}
              markers={markers}
              height={230}
              fillFirst
              yFormat={(v) => (active?.settlement === "binary" ? `${(v * 100).toFixed(0)}%` : fmtPrice(v, 0))}
              xFormat={clockTime}
              emptyMessage="waiting for the first quotes"
            />
          </div>

          <div style={{ padding: "4px 24px 26px" }}>
            <button
              onClick={() => setShowBook((v) => !v)}
              style={{
                display: "flex",
                alignItems: "center",
                gap: 8,
                padding: "10px 0",
                width: "100%",
                borderTop: "1px solid var(--rule-soft)",
              }}
            >
              <span style={{ color: "var(--ink-faint)", fontSize: 11, transform: showBook ? "rotate(90deg)" : "none", transition: "transform 140ms" }}>
                ▶
              </span>
              <span className="label" style={{ color: "var(--ink-dim)" }}>
                <Tooltip term={TERMS.book} below>order book</Tooltip>
              </span>
              <span style={{ fontSize: 11, color: "var(--ink-faint)" }}>
                — where the agents' resting orders sit
              </span>
            </button>
            {showBook && (
              <div style={{ maxWidth: 420, paddingTop: 6 }}>
                <OrderBook
                  book={active ? (books[active.symbol] ?? active.book) : null}
                  symbol={active?.symbol ?? ""}
                  mid={active?.mid ?? 0}
                  spreadFrac={active?.spread_frac ?? 0}
                  agentPrices={agentPrices}
                />
              </div>
            )}
          </div>
        </div>

        {/* ── right: why ─────────────────────────────────────────────── */}
        <div style={{ display: "flex", flexDirection: "column", minHeight: 0 }}>
          <div style={{ padding: "22px 20px 12px" }}>
            <SectionHead
              title="Why they traded"
              hint={connected ? "live" : "reconnecting…"}
              hintColor={connected ? "var(--green)" : "var(--red)"}
            />
            {selectedAgent !== undefined && (
              <button
                onClick={() => setSelectedAgent(undefined)}
                style={{
                  fontSize: 10,
                  letterSpacing: "0.1em",
                  color: "var(--amber)",
                  border: "1px solid #4a3c20",
                  padding: "3px 8px",
                  marginBottom: 12,
                }}
              >
                SHOWING ONE AGENT · CLEAR
              </button>
            )}
          </div>
          <div style={{ flexGrow: 1, minHeight: 0, overflowY: "auto", padding: "0 20px 24px" }}>
            <ReasoningFeed events={reasoning} filterAgent={selectedAgent} />
          </div>
        </div>
      </div>
    </div>
  );
}

/** The selected agent's open positions — what it is holding right now. */
function SelectedAgent({
  snapshot,
  agentId,
  onClear,
}: {
  snapshot: ArenaSnapshot;
  agentId: number;
  onClear: () => void;
}) {
  const agent = snapshot.agents?.find((a) => a.agent_id === agentId);
  if (!agent) return null;
  const identity = identityFor(agent.strategy);
  const positions = agent.positions ?? [];

  return (
    <div style={{ marginTop: 14, padding: "14px 16px", background: "var(--ground-inset)", borderLeft: `2px solid ${identity.color}` }}>
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline", gap: 12 }}>
        <span style={{ fontSize: 12.5, fontWeight: 600 }}>{agent.name} is holding</span>
        <button onClick={onClear} className="label" style={{ color: "var(--amber)" }}>
          close
        </button>
      </div>

      {positions.length === 0 ? (
        <div style={{ fontSize: 12, color: "var(--ink-dim)", marginTop: 8 }}>
          Nothing — it is all in cash, waiting for a signal it likes.
        </div>
      ) : (
        <div style={{ marginTop: 10, display: "flex", flexDirection: "column", gap: 8 }}>
          {positions.map((p) => (
            <div key={p.symbol} style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline", gap: 10 }}>
              <span style={{ fontSize: 12.5 }}>
                <span className="num">{p.qty > 0 ? "+" : ""}{p.qty.toFixed(4)}</span> {p.symbol}
                <span style={{ color: "var(--ink-faint)", fontSize: 11 }}> {p.qty > 0 ? " (betting it rises)" : " (betting it falls)"}</span>
              </span>
              <span
                className="num"
                style={{ fontSize: 12.5, color: p.unrealized_pnl >= 0 ? "var(--green)" : "var(--red)" }}
              >
                {p.unrealized_pnl >= 0 ? "+" : "−"}${Math.abs(p.unrealized_pnl).toFixed(2)}
              </span>
            </div>
          ))}
        </div>
      )}

      <div style={{ fontSize: 11.5, color: "var(--ink-faint)", marginTop: 12, lineHeight: 1.5 }}>
        Loses money when: {identity.risk.toLowerCase()}.
      </div>
    </div>
  );
}

function SectionHead({ title, hint, hintColor }: { title: string; hint?: string; hintColor?: string }) {
  return (
    <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 12, marginBottom: 12 }}>
      <span className="serif" style={{ fontSize: 19 }}>
        {title}
      </span>
      {hint && (
        <span className="label" style={{ color: hintColor ?? "var(--ink-label)" }}>
          {hint}
        </span>
      )}
    </div>
  );
}

function ChartLegend() {
  return (
    <div style={{ display: "flex", gap: 16, marginBottom: 8, flexWrap: "wrap" }}>
      <LegendItem color="var(--green)" label="bought" shape="up" />
      <LegendItem color="var(--red)" label="sold" shape="down" />
      <LegendItem color="var(--amber)" label="traded with another agent" shape="ring" />
    </div>
  );
}

function LegendItem({ color, label, shape }: { color: string; label: string; shape: "up" | "down" | "ring" }) {
  return (
    <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
      <svg width="9" height="9" viewBox="0 0 9 9" aria-hidden="true">
        {shape === "up" && <path d="M4.5 0.5 L8.5 7.5 L0.5 7.5 Z" fill={color} />}
        {shape === "down" && <path d="M4.5 8.5 L0.5 1.5 L8.5 1.5 Z" fill={color} />}
        {shape === "ring" && <circle cx="4.5" cy="4.5" r="3.5" fill="none" stroke={color} strokeWidth="1.6" />}
      </svg>
      <span style={{ fontSize: 11, color: "var(--ink-dim)" }}>{label}</span>
    </span>
  );
}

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
      <div className="serif" style={{ fontSize: 22 }}>
        {title}
      </div>
      <div style={{ fontSize: 13, color: "var(--ink-dim)", maxWidth: 460, lineHeight: 1.6 }}>{body}</div>
    </div>
  );
}
