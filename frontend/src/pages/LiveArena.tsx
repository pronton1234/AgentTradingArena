/**
 * The live arena.
 *
 * Everything on this page arrives over one WebSocket. REST is used once, on
 * mount, to paint an initial state — otherwise a viewer who opens the page
 * between 30-second ticks stares at an empty screen for half a minute.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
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
import { Chart, type Marker, type Series } from "../components/Chart";
import { Leaderboard } from "../components/Leaderboard";
import { OrderBook } from "../components/OrderBook";
import { ReasoningFeed } from "../components/ReasoningFeed";
import { clockTime, percent, price as fmtPrice } from "../lib/format";

const MAX_REASONING = 120;
const MAX_TICKS = 400;

export function LiveArena() {
  const [snapshot, setSnapshot] = useState<ArenaSnapshot | null>(null);
  const [leaderboard, setLeaderboard] = useState<LeaderboardRow[]>([]);
  const [reasoning, setReasoning] = useState<ReasoningEvent[]>([]);
  const [fills, setFills] = useState<Fill[]>([]);
  const [quotes, setQuotes] = useState<Record<string, Tick>>({});
  const [books, setBooks] = useState<Record<string, Book>>({});
  const [priceHistory, setPriceHistory] = useState<Record<string, { x: number; y: number }[]>>({});
  const [connected, setConnected] = useState(false);
  const [selectedSymbol, setSelectedSymbol] = useState<string | null>(null);
  const [selectedAgent, setSelectedAgent] = useState<number | undefined>();
  const [error, setError] = useState<string | null>(null);

  const socketRef = useRef<ArenaSocket | null>(null);

  // Initial paint from REST.
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const [snap, board, events, recentFills] = await Promise.all([
          api.arena(),
          api.leaderboard(),
          api.reasoning(MAX_REASONING),
          api.arenaFills(120),
        ]);
        if (cancelled) return;
        setSnapshot(snap);
        setLeaderboard(board);
        setReasoning(events);
        setFills(recentFills);
        if (snap.instruments?.length && !selectedSymbol) {
          setSelectedSymbol(snap.instruments[0]!.symbol);
        }
        // Seed the price series from the engine's own bar history so the chart
        // has a shape immediately rather than drawing itself one tick at a time.
        const seeded: Record<string, { x: number; y: number }[]> = {};
        for (const inst of snap.instruments ?? []) {
          if (inst.history?.length) {
            seeded[inst.symbol] = inst.history.map((b) => ({ x: b.ts, y: b.close }));
          }
        }
        if (Object.keys(seeded).length > 0) setPriceHistory(seeded);
      } catch (e) {
        if (!cancelled) setError(e instanceof Error ? e.message : String(e));
      }
    })();
    return () => {
      cancelled = true;
    };
    // Deliberately once on mount: the socket takes over from here.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Live updates.
  useEffect(() => {
    const socket = new ArenaSocket();
    socketRef.current = socket;

    const unsubscribers = [
      socket.onStatus(setConnected),

      socket.on<Tick>("prices", (message) => {
        const tick = message.data;
        setQuotes((prev) => ({ ...prev, [tick.symbol]: tick }));
        setPriceHistory((prev) => {
          const series = prev[tick.symbol] ?? [];
          const value = tick.last > 0 ? tick.last : (tick.bid + tick.ask) / 2;
          if (value <= 0) return prev;
          // Cap the series: a dashboard left open all day would otherwise
          // accumulate hundreds of thousands of points and grind to a halt.
          const next = [...series, { x: tick.ts, y: value }].slice(-MAX_TICKS);
          return { ...prev, [tick.symbol]: next };
        });
      }),

      socket.on<Book>("book", (message) => {
        const symbol = message.topic.slice(message.topic.indexOf(":") + 1);
        setBooks((prev) => ({ ...prev, [symbol]: message.data }));
      }),

      socket.on<ReasoningEvent>("reasoning", (message) => {
        setReasoning((prev) => [message.data, ...prev].slice(0, MAX_REASONING));
      }),

      socket.on<LeaderboardRow[]>("leaderboard", (message) => {
        if (Array.isArray(message.data)) setLeaderboard(message.data);
      }),
    ];

    socket.connect();
    return () => {
      for (const off of unsubscribers) off();
      socket.close();
    };
  }, []);

  // The snapshot and fills are polled slowly: they change on the tick, and a
  // socket topic for each would be more machinery than the value warrants.
  useEffect(() => {
    const id = setInterval(() => {
      api
        .arena()
        .then((snap) => {
          setSnapshot(snap);
          if (!selectedSymbol && snap.instruments?.length) {
            setSelectedSymbol(snap.instruments[0]!.symbol);
          }
        })
        .catch(() => {});
      api.arenaFills(120).then(setFills).catch(() => {});
    }, 15_000);
    return () => clearInterval(id);
  }, [selectedSymbol]);

  const instruments: InstrumentState[] = useMemo(() => {
    const base = snapshot?.instruments ?? [];
    // Merge the socket's fresher quote over the polled snapshot so the header
    // ticks between snapshots.
    return base.map((inst) => {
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

  const chartSeries: Series[] = useMemo(() => {
    if (!active) return [];
    const points = priceHistory[active.symbol] ?? [];
    return points.length > 1 ? [{ key: active.symbol, label: active.symbol, color: "var(--amber)", points }] : [];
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
        title: `${f.side} ${f.qty} @ ${f.price}${f.vs_agent ? " (agent vs agent)" : ""}`,
      }));
  }, [active, fills]);

  // Which price levels currently hold an agent's resting order.
  const agentPrices = useMemo(() => {
    const set = new Set<number>();
    for (const agent of snapshot?.agents ?? []) {
      for (const order of (agent.open_orders ?? []) as { symbol: string; price: number }[]) {
        if (order.symbol === active?.symbol) set.add(order.price);
      }
    }
    return set;
  }, [snapshot, active]);

  const handleSelectAgent = useCallback(
    (id: number) => setSelectedAgent((prev) => (prev === id ? undefined : id)),
    [],
  );

  if (error) {
    return <Notice title="Cannot reach the platform" body={error} />;
  }
  if (!snapshot) {
    return <Notice title="Connecting" body="Loading the arena…" />;
  }
  if (!snapshot.running) {
    return (
      <Notice
        title="No live session"
        body="The arena is not running. Start the platform with ARENA_AUTOSTART=1 to open a live session, or look at a completed backtest."
      />
    );
  }

  return (
    <div style={{ display: "flex", flexDirection: "column", minHeight: 0, flexGrow: 1 }}>
      {/* instrument strip */}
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
                minWidth: 190,
                textAlign: "left",
                padding: "13px 22px",
                borderRight: "1px solid var(--rule-soft)",
                background: isActive ? "var(--ground-raised)" : "transparent",
                boxShadow: isActive ? "inset 0 -2px 0 var(--amber)" : undefined,
              }}
            >
              <div style={{ display: "flex", alignItems: "baseline", gap: 9 }}>
                <span style={{ fontSize: 13, fontWeight: 600, color: inst.is_open ? "var(--ink)" : "var(--ink-dim)" }}>
                  {inst.symbol}
                </span>
                <span style={{ fontSize: 9, letterSpacing: "0.1em", color: "var(--ink-faint)" }}>
                  {inst.class.toUpperCase()}
                </span>
              </div>
              <div style={{ display: "flex", alignItems: "baseline", gap: 10, marginTop: 5 }}>
                <span
                  className="num"
                  style={{ fontSize: 20, color: inst.is_open ? "var(--ink)" : "var(--ink-dim)" }}
                >
                  {inst.settlement === "binary" ? percent(inst.mid, 1) : fmtPrice(inst.mid)}
                </span>
                {change != null && (
                  <span className="num" style={{ fontSize: 11, color: change >= 0 ? "var(--green)" : "var(--red)" }}>
                    {percent(change, 2, true)}
                  </span>
                )}
              </div>
              <div className="num" style={{ fontSize: 10, color: "var(--ink-faint)", marginTop: 3 }}>
                {inst.is_open ? `spread ${(inst.spread_frac * 10_000).toFixed(1)}bp` : "closed"}
              </div>
            </button>
          );
        })}
      </div>

      <div style={{ display: "grid", gridTemplateColumns: "minmax(0, 1fr) 330px", flexGrow: 1, minHeight: 0 }}>
        {/* left column */}
        <div style={{ display: "flex", flexDirection: "column", borderRight: "1px solid var(--rule)", minWidth: 0 }}>
          <div style={{ padding: "20px 26px 6px", borderBottom: "1px solid var(--rule)" }}>
            <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", marginBottom: 12 }}>
              <div style={{ display: "flex", alignItems: "baseline", gap: 12 }}>
                <span className="serif" style={{ fontSize: 19 }}>
                  {active?.symbol ?? "—"}
                </span>
                <span className="label">live · agent fills marked</span>
              </div>
              <ChartLegend />
            </div>
            <Chart
              series={chartSeries}
              markers={markers}
              height={264}
              fillFirst
              yFormat={(v) => (active?.settlement === "binary" ? `${(v * 100).toFixed(0)}%` : fmtPrice(v, 0))}
              xFormat={clockTime}
              emptyMessage="collecting ticks — the chart draws once a few quotes have arrived"
            />
          </div>

          <div style={{ padding: "20px 26px", flexGrow: 1, minHeight: 0, overflowY: "auto" }}>
            <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 14 }}>
              <span className="serif" style={{ fontSize: 19 }}>
                Leaderboard
              </span>
              <span className="label">
                paper capital · ${(snapshot.starting_cash ?? 0).toLocaleString("en-US")} each
              </span>
            </div>
            <Leaderboard rows={leaderboard} onSelect={handleSelectAgent} selected={selectedAgent} />

            {leaderboard
              .filter((row) => row.status === "halted")
              .map((row) => {
                const agent = snapshot.agents?.find((a) => a.agent_id === row.agent_id);
                return (
                  <div
                    key={row.agent_id}
                    style={{
                      display: "flex",
                      gap: 9,
                      alignItems: "flex-start",
                      marginTop: 14,
                      padding: "11px 13px",
                      background: "var(--ground-raised)",
                      borderLeft: "2px solid var(--red)",
                    }}
                  >
                    <svg width="14" height="14" viewBox="0 0 14 14" style={{ flexShrink: 0, marginTop: 1 }}>
                      <circle cx="7" cy="7" r="6" fill="none" stroke="var(--red)" strokeWidth="1.3" />
                      <path d="M7 4 L7 8" stroke="var(--red)" strokeWidth="1.3" strokeLinecap="round" />
                      <circle cx="7" cy="10.2" r="0.8" fill="var(--red)" />
                    </svg>
                    <div style={{ fontSize: 12, lineHeight: 1.5, color: "var(--ink-muted)" }}>
                      <span style={{ color: "var(--ink)", fontWeight: 500 }}>{row.agent_name} halted. </span>
                      {agent?.halt_reason ?? "Risk limit breached."} Resting quotes were pulled and it takes no
                      further orders this session.
                    </div>
                  </div>
                );
              })}
          </div>
        </div>

        {/* right column */}
        <div style={{ display: "flex", flexDirection: "column", minHeight: 0 }}>
          <div style={{ padding: "18px 20px", borderBottom: "1px solid var(--rule)" }}>
            <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", marginBottom: 12 }}>
              <span className="serif" style={{ fontSize: 17 }}>
                Book
              </span>
              <span className="label">{active?.symbol}</span>
            </div>
            <OrderBook
              book={active ? (books[active.symbol] ?? active.book) : null}
              symbol={active?.symbol ?? ""}
              mid={active?.mid ?? 0}
              spreadFrac={active?.spread_frac ?? 0}
              agentPrices={agentPrices}
            />
          </div>

          <div style={{ padding: "18px 20px", flexGrow: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
            <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", marginBottom: 13 }}>
              <span className="serif" style={{ fontSize: 17 }}>
                Reasoning
              </span>
              <span className="label" style={{ color: connected ? "var(--green)" : "var(--red)" }}>
                {connected ? "live" : "reconnecting"}
              </span>
            </div>
            {selectedAgent && (
              <button
                onClick={() => setSelectedAgent(undefined)}
                style={{
                  alignSelf: "flex-start",
                  marginBottom: 10,
                  fontSize: 10,
                  letterSpacing: "0.1em",
                  color: "var(--amber)",
                  border: "1px solid #4a3c20",
                  padding: "3px 8px",
                }}
              >
                CLEAR FILTER
              </button>
            )}
            <div style={{ flexGrow: 1, minHeight: 0 }}>
              <ReasoningFeed events={reasoning} filterAgent={selectedAgent} />
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

function ChartLegend() {
  return (
    <div style={{ display: "flex", gap: 15 }}>
      <LegendItem color="var(--green)" label="buy" shape="up" />
      <LegendItem color="var(--red)" label="sell" shape="down" />
      <LegendItem color="var(--amber)" label="agent vs agent" shape="ring" />
    </div>
  );
}

function LegendItem({ color, label, shape }: { color: string; label: string; shape: "up" | "down" | "ring" }) {
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 6 }}>
      <svg width="9" height="9" viewBox="0 0 9 9">
        {shape === "up" && <path d="M4.5 0.5 L8.5 7.5 L0.5 7.5 Z" fill={color} />}
        {shape === "down" && <path d="M4.5 8.5 L0.5 1.5 L8.5 1.5 Z" fill={color} />}
        {shape === "ring" && <circle cx="4.5" cy="4.5" r="3.5" fill="none" stroke={color} strokeWidth="1.6" />}
      </svg>
      <span className="label" style={{ color: "var(--ink-dim)" }}>
        {label}
      </span>
    </div>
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
