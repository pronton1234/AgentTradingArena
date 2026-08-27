/**
 * Your agents, trading real prices with paper money.
 *
 * Bounded on purpose, and the page says so rather than letting somebody find
 * the limits by hitting them: how many you may run, how long one lasts, how
 * often it thinks. A live run is the expensive thing here — a sandboxed
 * decision every tick for up to a week — so the controls that decide the cost
 * are the ones on screen.
 */

import { useCallback, useEffect, useState } from "react";
import { ApiError, api } from "../api/client";
import { UpgradePrompt } from "../components/UpgradePrompt";
import { InstrumentSearch, useSearchHotkey } from "../components/InstrumentSearch";
import { money, percent } from "../lib/format";
import { Chart } from "../components/Chart";
import { ReasoningFeed } from "../components/ReasoningFeed";
import type { LiveRun, LiveRunDetail, Match, SavedAgent } from "../api/types";

const TICKS = [
  { label: "1 min", seconds: 60 },
  { label: "5 min", seconds: 300 },
  { label: "15 min", seconds: 900 },
];

const MAX_SYMBOLS = 5;

export function LiveRuns({
  signedIn,
  onSignIn,
  onSeePlans,
  onBuildAgent,
}: {
  signedIn: boolean;
  onSignIn: () => void;
  onSeePlans: () => void;
  onBuildAgent: () => void;
}) {
  const [runs, setRuns] = useState<LiveRun[]>([]);
  const [limit, setLimit] = useState(0);
  const [mine, setMine] = useState<SavedAgent[]>([]);
  const [agentID, setAgentID] = useState<number | null>(null);
  const [symbols, setSymbols] = useState<string[]>(["BTC-USD"]);
  const [capital, setCapital] = useState("100000");
  const [tick, setTick] = useState(300);
  const [isPublic, setPublic] = useState(false);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [paywall, setPaywall] = useState<ApiError | null>(null);
  const [picking, setPicking] = useState(false);
  const [open, setOpen] = useState<string | null>(null);
  useSearchHotkey(() => setPicking(true));

  const refresh = useCallback(() => {
    if (!signedIn) return;
    api
      .liveRuns()
      .then((r) => {
        setRuns(r.runs);
        setLimit(r.limit);
      })
      .catch(() => {});
  }, [signedIn]);

  useEffect(refresh, [refresh]);

  // A run ticks in minutes, so polling in seconds is plenty and costs nothing
  // next to a websocket that would need its own per-run topic.
  useEffect(() => {
    if (!signedIn) return;
    const timer = window.setInterval(refresh, 15_000);
    return () => window.clearInterval(timer);
  }, [signedIn, refresh]);

  useEffect(() => {
    if (!signedIn) return;
    api
      .myAgents()
      .then((list) => {
        setMine(list);
        setAgentID((cur) => cur ?? list[0]?.id ?? null);
      })
      .catch(() => {});
  }, [signedIn]);

  const active = runs.filter((r) => r.status === "running");

  const start = async () => {
    if (!agentID) return;
    setBusy(true);
    setProblem("");
    setPaywall(null);
    try {
      await api.startLiveRun({
        agent_id: agentID,
        symbols,
        starting_cash: Number(capital) || 0,
        tick_seconds: tick,
        public: isPublic,
      });
      refresh();
    } catch (e) {
      if (e instanceof ApiError && e.isPaywall) setPaywall(e);
      else setProblem(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const stop = async (id: string) => {
    try {
      await api.stopLiveRun(id);
      refresh();
    } catch (e) {
      setProblem(e instanceof Error ? e.message : String(e));
    }
  };

  const toggle = async (run: LiveRun) => {
    try {
      await api.setLiveRunPublic(run.id, !run.public);
      refresh();
    } catch {
      /* the next refresh will show the truth */
    }
  };

  return (
    <div style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      <div style={{ maxWidth: 900, margin: "0 auto", padding: "28px 26px 70px" }}>
        <h1 className="serif" style={{ fontSize: 32, margin: "0 0 8px", lineHeight: 1.15 }}>
          Run an agent on the real thing
        </h1>
        <p style={{ margin: "0 0 24px", fontSize: 14.5, color: "var(--ink-dim)", lineHeight: 1.65, maxWidth: "60ch" }}>
          Real prices, arriving in real time, with paper money. The same engine and the same costs as
          a backtest — the difference is that nothing has happened yet, so there is nothing to fit
          to. A run lasts up to seven days and then stops on its own.
        </p>

        {!signedIn ? (
          <Notice>
            <button onClick={onSignIn} style={{ color: "var(--amber)" }}>Sign in</button> to run an
            agent live.
          </Notice>
        ) : mine.length === 0 ? (
          <Notice>
            You have not written an agent yet.{" "}
            <button onClick={onBuildAgent} style={{ color: "var(--amber)" }}>Build one</button> and
            it will appear here.
          </Notice>
        ) : (
          <section
            style={{
              border: "1px solid var(--rule-soft)",
              borderRadius: 10,
              background: "var(--ground-raised)",
              padding: 18,
              marginBottom: 26,
            }}
          >
            <Row label="Agent">
              <select
                value={agentID ?? ""}
                onChange={(e) => setAgentID(Number(e.target.value))}
                style={select}
              >
                {mine.map((a) => (
                  <option key={a.id} value={a.id}>{a.name}</option>
                ))}
              </select>
            </Row>

            <Row label="Markets">
              <div style={{ display: "flex", gap: 6, flexWrap: "wrap", alignItems: "center" }}>
                {symbols.map((s) => (
                  <button
                    key={s}
                    onClick={() => setSymbols((prev) => prev.filter((x) => x !== s))}
                    title="Remove"
                    style={{
                      fontFamily: "var(--mono)",
                      fontSize: 12,
                      padding: "5px 10px",
                      borderRadius: 5,
                      background: "var(--ground-float)",
                      border: "1px solid var(--rule)",
                      color: "var(--ink)",
                    }}
                  >
                    {s} <span style={{ color: "var(--ink-faint)" }}>×</span>
                  </button>
                ))}
                {symbols.length < MAX_SYMBOLS && (
                  <button
                    onClick={() => setPicking(true)}
                    style={{
                      fontSize: 12,
                      padding: "5px 10px",
                      borderRadius: 5,
                      border: "1px dashed var(--rule)",
                      color: "var(--ink-dim)",
                    }}
                  >
                    + add market
                  </button>
                )}
              </div>
              <Hint>Up to {MAX_SYMBOLS}. More than a handful and each gets too little of the account to matter.</Hint>
            </Row>

            <Row label="Starting with">
              <div style={{ display: "flex", alignItems: "center", gap: 6, ...field }}>
                <span style={{ color: "var(--ink-faint)" }}>$</span>
                <input
                  value={capital}
                  onChange={(e) => setCapital(e.target.value.replace(/[^0-9]/g, ""))}
                  inputMode="numeric"
                  aria-label="Starting capital"
                  style={{
                    width: 100,
                    background: "transparent",
                    border: "none",
                    color: "var(--ink)",
                    fontFamily: "var(--mono)",
                    fontSize: 13.5,
                  }}
                />
              </div>
              <Hint>Between $1,000 and $10,000,000.</Hint>
            </Row>

            <Row label="Decides every">
              <div style={{ display: "flex", gap: 4 }}>
                {TICKS.map((t) => (
                  <button
                    key={t.seconds}
                    onClick={() => setTick(t.seconds)}
                    style={{
                      fontFamily: "var(--mono)",
                      fontSize: 12,
                      padding: "5px 11px",
                      borderRadius: 5,
                      color: tick === t.seconds ? "var(--ground)" : "var(--ink-dim)",
                      background: tick === t.seconds ? "var(--amber)" : "var(--ground-inset)",
                    }}
                  >
                    {t.label}
                  </button>
                ))}
              </div>
              <Hint>
                A strategy reading daily indicators does not get better at one-minute resolution —
                it just costs more.
              </Hint>
            </Row>

            <Row label="Visible to">
              <button
                onClick={() => setPublic((v) => !v)}
                style={{
                  fontSize: 12.5,
                  padding: "6px 12px",
                  borderRadius: 5,
                  border: "1px solid var(--rule)",
                  color: isPublic ? "var(--amber)" : "var(--ink-dim)",
                  background: "var(--ground-inset)",
                }}
              >
                {isPublic ? "Everyone, on the live arena" : "Only me"}
              </button>
            </Row>

            {paywall && (
              <UpgradePrompt
                error={paywall}
                onUpgrade={paywall.upgrade === "free" ? onSignIn : onSeePlans}
                onDismiss={() => setPaywall(null)}
              />
            )}
            {problem && (
              <div style={{ margin: "10px 0", fontSize: 12.5, color: "var(--red)" }}>{problem}</div>
            )}

            <button
              onClick={start}
              disabled={busy || !agentID || symbols.length === 0}
              style={{
                marginTop: 6,
                padding: "10px 20px",
                borderRadius: 7,
                border: "none",
                fontSize: 13.5,
                fontWeight: 600,
                background: agentID && symbols.length ? "var(--amber)" : "var(--ground-inset)",
                color: agentID && symbols.length ? "var(--ground)" : "var(--ink-faint)",
              }}
            >
              {busy ? "Starting…" : "Start it"}
            </button>
            {limit > 0 && (
              <span style={{ marginLeft: 12, fontSize: 12, color: "var(--ink-faint)" }}>
                {active.length} of {limit} running
              </span>
            )}
          </section>
        )}

        {runs.length > 0 && (
          <>
            <h2 className="serif" style={{ fontSize: 19, margin: "0 0 12px" }}>
              Your runs
            </h2>
            <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
              {runs.map((run) => (
                <RunCard
                  key={run.id}
                  run={run}
                  open={open === run.id}
                  onOpen={() => setOpen(open === run.id ? null : run.id)}
                  onStop={() => stop(run.id)}
                  onToggle={() => toggle(run)}
                />
              ))}
            </div>
          </>
        )}
      </div>

      <InstrumentSearch
        open={picking}
        onClose={() => setPicking(false)}
        onPick={(match: Match) => {
          setSymbols((prev) =>
            prev.includes(match.symbol) || prev.length >= MAX_SYMBOLS
              ? prev
              : [...prev, match.symbol],
          );
          setPicking(false);
        }}
      />
    </div>
  );
}

function RunCard({
  run,
  open,
  onOpen,
  onStop,
  onToggle,
}: {
  run: LiveRun;
  open: boolean;
  onOpen: () => void;
  onStop: () => void;
  onToggle: () => void;
}) {
  const live = run.status === "running";
  const ends = new Date(run.expires_at);
  const hoursLeft = Math.max(0, (ends.getTime() - Date.now()) / 3_600_000);

  return (
    <div
      style={{
        border: `1px solid ${live ? "var(--amber-dim)" : "var(--rule-soft)"}`,
        borderRadius: 9,
        background: "var(--ground-raised)",
        padding: "13px 15px",
      }}
    >
    <div style={{ display: "flex", alignItems: "center", gap: 14, flexWrap: "wrap" }}>
      <div style={{ minWidth: 0, flex: 1 }}>
        <div style={{ display: "flex", alignItems: "center", gap: 9, flexWrap: "wrap" }}>
          <span style={{ fontSize: 14, color: "var(--ink)" }}>{run.agent_name}</span>
          <Status status={run.status} />
          {run.public && (
            <span className="label" style={{ fontSize: 9, color: "var(--amber)" }}>public</span>
          )}
        </div>
        <div className="mono" style={{ fontSize: 11.5, color: "var(--ink-dim)", marginTop: 4 }}>
          {run.symbols.join(" · ")} · {money(run.starting_cash, 0)} · every{" "}
          {run.tick_seconds >= 60 ? `${run.tick_seconds / 60}m` : `${run.tick_seconds}s`}
        </div>
        {run.error && (
          <div style={{ fontSize: 11.5, color: "var(--red)", marginTop: 4 }}>{run.error}</div>
        )}
      </div>

      {live && (
        <>
          <span style={{ fontSize: 11.5, color: "var(--ink-faint)", whiteSpace: "nowrap" }}>
            {hoursLeft >= 24
              ? `${Math.floor(hoursLeft / 24)}d left`
              : `${Math.max(1, Math.round(hoursLeft))}h left`}
          </span>
          <button onClick={onToggle} style={smallButton}>
            {run.public ? "Make private" : "Make public"}
          </button>
          <button onClick={onStop} style={{ ...smallButton, color: "var(--red)" }}>
            Stop
          </button>
        </>
      )}
      <button onClick={onOpen} style={smallButton}>
        {open ? "Hide" : "Watch"}
      </button>
    </div>

    {open && <RunDetail id={run.id} startingCash={run.starting_cash} agentID={run.agent_id} />}
    </div>
  );
}

/**
 * What a run has actually done: its equity against where it started, and what
 * it was thinking when it acted.
 *
 * Loaded on demand rather than with the list. Somebody with three runs is
 * usually watching one of them, and fetching every curve and transcript to
 * render three collapsed rows would be work nobody asked for.
 */
function RunDetail({
  id,
  startingCash,
  agentID,
}: {
  id: string;
  startingCash: number;
  agentID: number;
}) {
  const [detail, setDetail] = useState<LiveRunDetail | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let stop = false;
    const load = () => {
      api
        .liveRun(id)
        .then((d) => { if (!stop) setDetail(d); })
        .catch(() => { if (!stop) setFailed(true); });
    };
    load();
    // A run decides in minutes; polling on that scale is plenty and costs far
    // less than a websocket topic per run would.
    const timer = window.setInterval(load, 20_000);
    return () => {
      stop = true;
      window.clearInterval(timer);
    };
  }, [id]);

  if (failed) {
    return <Detail>Could not load this run.</Detail>;
  }
  if (!detail) {
    return <Detail>Loading…</Detail>;
  }

  const points = detail.equity.map((p) => ({ x: p.ts / 1e6, y: p.equity }));
  const last = detail.equity[detail.equity.length - 1];
  const move = last ? (last.equity - startingCash) / startingCash : 0;
  const up = move >= 0;

  return (
    <div style={{ marginTop: 14, paddingTop: 14, borderTop: "1px solid var(--rule-faint)" }}>
      {points.length === 0 ? (
        <Detail>
          {detail.live
            ? "Nothing decided yet — the first tick has not landed."
            : "This run recorded no equity."}
        </Detail>
      ) : (
        <>
          <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 6 }}>
            <span className="num" style={{ fontSize: 20, color: "var(--ink)" }}>
              {money(last!.equity, 0)}
            </span>
            <span
              className="num"
              style={{ fontSize: 13, color: up ? "var(--green)" : "var(--red)" }}
            >
              {percent(move, 2, true)}
            </span>
            <span style={{ fontSize: 11, color: "var(--ink-faint)" }}>
              against {money(startingCash, 0)} to start
            </span>
          </div>
          <Chart
            series={[{ key: "equity", label: "equity", color: up ? "var(--green)" : "var(--red)", points }]}
            height={170}
            // Anchor the axis to the starting balance: a curve that never shows
            // the line it began at makes a 0.4% wobble look like a collapse.
            includeY={startingCash}
            fillFirst
            xFormat={(v) =>
              new Date(v).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })
            }
          />
        </>
      )}

      <div style={{ marginTop: 12 }}>
        <div className="label" style={{ fontSize: 10, color: "var(--ink-label)", marginBottom: 6 }}>
          What it has been thinking
        </div>
        <div style={{ maxHeight: 220, overflowY: "auto" }}>
          <ReasoningFeed events={detail.reasoning} filterAgent={agentID} />
        </div>
      </div>
    </div>
  );
}

function Detail({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        marginTop: 14,
        paddingTop: 14,
        borderTop: "1px solid var(--rule-faint)",
        fontSize: 12.5,
        color: "var(--ink-dim)",
      }}
    >
      {children}
    </div>
  );
}

function Status({ status }: { status: LiveRun["status"] }) {
  const tone =
    status === "running" ? "var(--green)" : status === "failed" ? "var(--red)" : "var(--ink-faint)";
  const label =
    status === "expired" ? "finished its week" : status === "stopped" ? "stopped" : status;
  return (
    <span className="label" style={{ fontSize: 9.5, color: tone, letterSpacing: "0.08em" }}>
      {label}
    </span>
  );
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div style={{ display: "flex", gap: 16, alignItems: "flex-start", marginBottom: 15 }}>
      <span
        className="label"
        style={{ fontSize: 10, color: "var(--ink-label)", width: 104, flexShrink: 0, paddingTop: 7 }}
      >
        {label}
      </span>
      <div style={{ flex: 1, minWidth: 0 }}>{children}</div>
    </div>
  );
}

function Hint({ children }: { children: React.ReactNode }) {
  return (
    <div style={{ marginTop: 5, fontSize: 11.5, color: "var(--ink-faint)", lineHeight: 1.5 }}>
      {children}
    </div>
  );
}

function Notice({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        padding: "12px 15px",
        borderRadius: 8,
        background: "var(--ground-raised)",
        border: "1px solid var(--rule-soft)",
        fontSize: 13.5,
        color: "var(--ink-muted)",
        marginBottom: 24,
      }}
    >
      {children}
    </div>
  );
}

const field: React.CSSProperties = {
  padding: "7px 11px",
  borderRadius: 6,
  border: "1px solid var(--rule)",
  background: "var(--ground-inset)",
  display: "inline-flex",
};

const select: React.CSSProperties = {
  ...field,
  color: "var(--ink)",
  fontSize: 13.5,
  minWidth: 200,
};

const smallButton: React.CSSProperties = {
  fontSize: 12,
  padding: "5px 11px",
  borderRadius: 5,
  border: "1px solid var(--rule)",
  color: "var(--ink-dim)",
  background: "transparent",
  whiteSpace: "nowrap",
};
