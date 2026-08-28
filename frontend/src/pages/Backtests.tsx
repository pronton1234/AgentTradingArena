/**
 * The lab: test an agent against history.
 *
 * This page had one job it could not do. It offered three fixed presets over
 * fixed symbol sets, running only the four built-in strategies — so the agent
 * you had just written in the editor could not be tested at all, which is the
 * single thing this site exists for.
 *
 * It is now built around the three choices a test actually needs: who trades,
 * what they trade, and over what period. Your own agents sit at the top of the
 * roster, because they are the reason you are here; the built-ins are there to
 * measure against.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { ApiError, api } from "../api/client";
import { InstrumentSearch, useSearchHotkey } from "../components/InstrumentSearch";
import { UpgradePrompt } from "../components/UpgradePrompt";
import { identityFor, STRATEGIES } from "../lib/agents";
import { relativeTime } from "../lib/format";
import type { Match, SavedAgent, Session, Universe } from "../api/types";

/** One competitor in a run: either something you wrote, or a built-in. */
interface Contender {
  key: string;
  label: string;
  detail: string;
  colour: string;
  /** Set for an agent the platform stores. */
  agentId?: number;
  /** Set for a built-in strategy. */
  strategy?: string;
}

const PERIODS: { key: string; label: string; years: number; months?: number; interval: string }[] = [
  { key: "3m", label: "3 months", years: 0, months: 3, interval: "1h" },
  { key: "1y", label: "1 year", years: 1, interval: "1d" },
  { key: "2y", label: "2 years", years: 2, interval: "1d" },
  { key: "3y", label: "3 years", years: 3, interval: "1d" },
  { key: "5y", label: "5 years", years: 5, interval: "1d" },
];

/** Somewhere to start, so the page is never an empty form. */
const SUGGESTED: Match[] = [
  { symbol: "BTC-USD", name: "Bitcoin", class: "crypto", venue: "COINBASE", chartable: true },
  { symbol: "ETH-USD", name: "Ethereum", class: "crypto", venue: "COINBASE", chartable: true },
  { symbol: "NVDA", name: "NVIDIA", class: "equity", venue: "NASDAQ", chartable: true },
  { symbol: "SPY", name: "S&P 500 ETF", class: "equity", venue: "NYSE", chartable: true },
];

export function Backtests({
  onOpen,
  signedIn,
  onSignIn,
  onBuildAgent,
  onSeePlans,
}: {
  onOpen: (id: string) => void;
  signedIn: boolean;
  onSignIn: () => void;
  onBuildAgent: () => void;
  onSeePlans: () => void;
}) {
  const [mine, setMine] = useState<SavedAgent[]>([]);
  const [markets, setMarkets] = useState<Match[]>([SUGGESTED[0]!]);
  const [chosenAgents, setChosenAgents] = useState<string[]>([]);
  const [period, setPeriod] = useState("1y");
  const [searchOpen, setSearchOpen] = useState(false);
  const [runs, setRuns] = useState<Session[]>([]);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);
  const [paywall, setPaywall] = useState<ApiError | null>(null);
  // Starting capital, as typed. Kept as a string so the field can be empty
  // mid-edit without snapping back to a number the moment somebody clears it.
  const [capital, setCapital] = useState("100000");
  // Which pool the agent chooses from. Empty means the hand-picked list below,
  // which is the special case rather than the default.
  const [universe, setUniverse] = useState<string>("");
  const [universes, setUniverses] = useState<Universe[]>([]);

  useEffect(() => {
    const abort = new AbortController();
    api.universes(abort.signal).then(setUniverses).catch(() => {});
    return () => abort.abort();
  }, []);

  useSearchHotkey(() => setSearchOpen(true));

  const refresh = useCallback(() => {
    api.backtests(25).then(setRuns).catch(() => setRuns([]));
  }, []);
  useEffect(refresh, [refresh]);

  useEffect(() => {
    if (!signedIn) {
      setMine([]);
      return;
    }
    api.myAgents().then(setMine).catch(() => setMine([]));
  }, [signedIn]);

  // Anything still running is worth watching without a reload.
  useEffect(() => {
    if (!runs.some((r) => r.status === "queued" || r.status === "running")) return;
    const timer = window.setInterval(refresh, 2500);
    return () => window.clearInterval(timer);
  }, [runs, refresh]);

  const roster: Contender[] = useMemo(() => {
    // Yours first: they are the reason for the page. The built-ins follow as
    // the thing to measure against.
    const authored = mine
      .filter((a) => a.kind === "authored")
      .map((a) => ({
        key: `agent:${a.id}`,
        label: a.name,
        detail: "yours",
        colour: "var(--amber)",
        agentId: a.id,
      }));
    const builtIn = STRATEGIES.map((strategy) => {
      const identity = identityFor(strategy);
      return {
        key: `strategy:${strategy}`,
        label: strategy.replace("_", " "),
        detail: identity.tagline,
        colour: identity.color,
        strategy,
      };
    });
    return [...authored, ...builtIn];
  }, [mine]);

  // Default to something runnable: your newest agent against momentum, or the
  // two built-ins if you have not written one yet.
  //
  // `touched` rather than "is the selection empty": the roster arrives in two
  // stages, built-ins first and your agents after the fetch, so a default set
  // on the first pass would stick and a signed-in user would find the
  // built-ins selected and their own agent ignored.
  const [touched, setTouched] = useState(false);
  useEffect(() => {
    if (touched) return;
    const yours = roster.find((c) => c.agentId !== undefined);
    setChosenAgents(
      yours ? [yours.key, "strategy:momentum"] : ["strategy:momentum", "strategy:contrarian"],
    );
  }, [roster, touched]);

  const toggleAgent = (key: string) => {
    setTouched(true);
    setChosenAgents((prev) =>
      prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key],
    );
  };

  const removeMarket = (symbol: string) =>
    setMarkets((prev) => (prev.length > 1 ? prev.filter((m) => m.symbol !== symbol) : prev));

  const run = async () => {
    setProblem(null);
    const spec = PERIODS.find((p) => p.key === period) ?? PERIODS[1]!;
    const to = new Date();
    const from = new Date();
    if (spec.months) from.setMonth(from.getMonth() - spec.months);
    else from.setFullYear(from.getFullYear() - spec.years);

    const agents = chosenAgents
      .map((key) => roster.find((c) => c.key === key))
      .filter((c): c is Contender => c !== undefined)
      .map((c) =>
        c.agentId !== undefined
          ? { agent_id: c.agentId }
          : { name: c.strategy!, strategy: c.strategy! },
      );

    if (agents.length === 0) {
      setProblem("Pick at least one agent to run.");
      return;
    }

    setBusy(true);
    setPaywall(null);
    try {
      const session = await api.submitBacktest({
        ...(universe ? { universe } : { symbols: markets.map((m) => m.symbol) }),
        interval: spec.interval,
        from: from.toISOString().slice(0, 10),
        to: to.toISOString().slice(0, 10),
        starting_cash: Number(capital) || 0,
        agents,
        // The deterministic core, not a model call per bar: a five-year daily
        // run is over a thousand decisions per agent, and metering that
        // against somebody's key would make testing your own work expensive.
        llm_every_n: 0,
      });
      refresh();
      onOpen(session.id);
    } catch (e) {
      // A refusal on plan grounds is not an error to apologise for — it is an
      // offer. It gets its own presentation rather than being flattened into
      // the same red line as "no such symbol".
      if (e instanceof ApiError && e.isPaywall) {
        setPaywall(e);
        setProblem("");
      } else {
        setProblem(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setBusy(false);
    }
  };

  const runnableAgents = chosenAgents.length;

  return (
    <div style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      <div style={{ maxWidth: 1000, margin: "0 auto", padding: "28px 26px 60px" }}>
        <h1 className="serif" style={{ fontSize: 32, margin: "0 0 8px", lineHeight: 1.15 }}>
          See what it would have bought
        </h1>
        <p style={{ margin: "0 0 26px", color: "var(--ink-dim)", fontSize: 14, maxWidth: 640, lineHeight: 1.6 }}>
          Give an agent a universe and it decides what to own and when to change its mind — over
          years of real prices, in a few seconds, with the same spread, fees and market impact the
          live arena charges. Buy-and-hold runs alongside as the bar to clear.
        </p>

        <Step n={1} title="Who trades">
          {!signedIn ? (
            <Prompt>
              <button onClick={onSignIn} style={{ color: "var(--amber)" }}>Sign in</button> to test
              your own agents. The built-ins below work without an account.
            </Prompt>
          ) : mine.filter((a) => a.kind === "authored").length === 0 ? (
            <Prompt>
              You have not written an agent yet.{" "}
              <button onClick={onBuildAgent} style={{ color: "var(--amber)" }}>
                Describe one in plain English
              </button>{" "}
              and it will appear here.
            </Prompt>
          ) : null}

          <div style={{ display: "flex", gap: 7, flexWrap: "wrap" }}>
            {roster.map((c) => {
              const on = chosenAgents.includes(c.key);
              return (
                <button
                  key={c.key}
                  onClick={() => toggleAgent(c.key)}
                  title={c.detail}
                  style={{
                    display: "flex",
                    alignItems: "center",
                    gap: 7,
                    padding: "6px 12px",
                    borderRadius: 4,
                    border: `1px solid ${on ? c.colour : "var(--rule)"}`,
                    background: on ? "var(--ground-inset)" : "transparent",
                    fontSize: 12.5,
                    color: on ? "var(--ink)" : "var(--ink-dim)",
                  }}
                >
                  <span
                    style={{
                      width: 7, height: 7, borderRadius: "50%",
                      background: on ? c.colour : "var(--rule)",
                    }}
                  />
                  {c.label}
                  {c.agentId !== undefined && (
                    <span className="label" style={{ color: "var(--amber)", fontSize: 9 }}>
                      yours
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        </Step>

        <Step n={2} title="What they choose from">
          <div style={{ display: "flex", gap: 6, flexWrap: "wrap", marginBottom: 12 }}>
            {universes.map((u) => (
              <button
                key={u.name}
                onClick={() => setUniverse(u.name)}
                title={u.as_of ? `Membership compiled ${u.as_of}` : undefined}
                style={{
                  padding: "7px 12px",
                  borderRadius: 6,
                  fontSize: 12.5,
                  textAlign: "left",
                  border: `1px solid ${universe === u.name ? "var(--amber-dim)" : "var(--rule-soft)"}`,
                  background: universe === u.name ? "var(--ground-float)" : "var(--ground-raised)",
                  color: universe === u.name ? "var(--amber-bright)" : "var(--ink)",
                }}
              >
                {u.label}
                <span style={{ color: "var(--ink-faint)", marginLeft: 6 }}>{u.count}</span>
              </button>
            ))}
            <button
              onClick={() => setUniverse("")}
              style={{
                padding: "7px 12px",
                borderRadius: 6,
                fontSize: 12.5,
                border: `1px solid ${universe === "" ? "var(--amber-dim)" : "var(--rule-soft)"}`,
                background: universe === "" ? "var(--ground-float)" : "transparent",
                color: universe === "" ? "var(--amber-bright)" : "var(--ink-dim)",
              }}
            >
              just these markets
            </button>
          </div>

          {universe ? (
            <p style={{ margin: 0, fontSize: 11.5, color: "var(--ink-faint)", lineHeight: 1.6 }}>
              The agent decides what to own out of{" "}
              {universes.find((u) => u.name === universe)?.count ?? 0} names, and when to change its
              mind. Membership is a dated snapshot, not a live index.
            </p>
          ) : (
          <div style={{ display: "flex", gap: 7, flexWrap: "wrap", alignItems: "center" }}>
            {markets.map((m) => (
              <span
                key={m.symbol}
                style={{
                  display: "flex",
                  alignItems: "center",
                  gap: 8,
                  padding: "6px 10px",
                  borderRadius: 4,
                  border: "1px solid var(--rule)",
                  background: "var(--ground-raised)",
                  fontSize: 12.5,
                }}
              >
                <span className="num" style={{ color: "var(--ink)" }}>{m.symbol}</span>
                {markets.length > 1 && (
                  <button
                    onClick={() => removeMarket(m.symbol)}
                    aria-label={`Remove ${m.symbol}`}
                    style={{ color: "var(--ink-faint)", fontSize: 13, lineHeight: 1 }}
                  >
                    ×
                  </button>
                )}
              </span>
            ))}
            <button
              onClick={() => setSearchOpen(true)}
              style={{
                padding: "6px 12px",
                borderRadius: 4,
                border: "1px dashed var(--rule)",
                color: "var(--ink-dim)",
                fontSize: 12.5,
              }}
            >
              + any market
            </button>
          </div>
          )}
          {!universe && (
            <p style={{ margin: "8px 0 0", fontSize: 11.5, color: "var(--ink-faint)" }}>
              Up to ten, hand-picked. Every Coinbase pair and every listed stock. Prediction markets
              chart live, but a contract that has already resolved cannot be backtested honestly.
            </p>
          )}
        </Step>

        <Step n={3} title="Starting with">
          <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
            <div
              style={{
                display: "flex",
                alignItems: "center",
                gap: 6,
                padding: "7px 11px",
                borderRadius: 6,
                border: "1px solid var(--rule)",
                background: "var(--ground-inset)",
              }}
            >
              <span style={{ color: "var(--ink-faint)", fontSize: 14 }}>$</span>
              <input
                value={capital}
                onChange={(e) => setCapital(e.target.value.replace(/[^0-9]/g, ""))}
                inputMode="numeric"
                aria-label="Starting capital"
                style={{
                  width: 96,
                  background: "transparent",
                  border: "none",
                  color: "var(--ink)",
                  fontFamily: "var(--mono)",
                  fontSize: 14,
                }}
              />
            </div>
            {[10_000, 100_000, 1_000_000].map((v) => (
              <button
                key={v}
                onClick={() => setCapital(String(v))}
                style={{
                  fontFamily: "var(--mono)",
                  fontSize: 11.5,
                  padding: "5px 10px",
                  borderRadius: 5,
                  color: Number(capital) === v ? "var(--ground)" : "var(--ink-dim)",
                  background: Number(capital) === v ? "var(--amber)" : "var(--ground-raised)",
                }}
              >
                {v >= 1_000_000 ? `${v / 1_000_000}M` : `${v / 1_000}k`}
              </button>
            ))}
          </div>
          <p style={{ margin: "8px 0 0", fontSize: 11.5, color: "var(--ink-faint)" }}>
            Between $1,000 and $10,000,000. Size matters here: market impact grows with the order,
            so the same strategy does not scale linearly.
          </p>
        </Step>

        <Step n={4} title="Over how long">
          <div style={{ display: "flex", gap: 4, flexWrap: "wrap" }}>
            {PERIODS.map((p) => (
              <button
                key={p.key}
                onClick={() => setPeriod(p.key)}
                style={{
                  fontSize: 12,
                  padding: "5px 13px",
                  borderRadius: 4,
                  fontFamily: "var(--mono)",
                  color: period === p.key ? "var(--ground)" : "var(--ink-dim)",
                  background: period === p.key ? "var(--amber)" : "transparent",
                  border: `1px solid ${period === p.key ? "var(--amber)" : "var(--rule)"}`,
                }}
              >
                {p.label}
              </button>
            ))}
          </div>
          <p style={{ margin: "8px 0 0", fontSize: 11.5, color: "var(--ink-faint)" }}>
            {PERIODS.find((p) => p.key === period)?.interval === "1h"
              ? "Hourly bars — finer, and only available for a few months back."
              : "Daily bars, which is what history reaches back years at."}
          </p>
        </Step>

        {paywall && (
          <UpgradePrompt
            error={paywall}
            onUpgrade={paywall.upgrade === "free" ? onSignIn : onSeePlans}
            onDismiss={() => setPaywall(null)}
          />
        )}

        {problem && (
          <div
            role="status"
            style={{
              margin: "0 0 16px",
              padding: "10px 13px",
              borderRadius: 5,
              fontSize: 12.5,
              background: "var(--red-wash)",
              color: "var(--red)",
            }}
          >
            {problem}
          </div>
        )}

        <button
          onClick={run}
          disabled={busy || runnableAgents === 0}
          style={{
            background: runnableAgents > 0 && !busy ? "var(--amber)" : "var(--ground-inset)",
            color: runnableAgents > 0 && !busy ? "var(--ground)" : "var(--ink-faint)",
            border: "none",
            borderRadius: 5,
            padding: "11px 24px",
            fontSize: 14,
            fontWeight: 500,
          }}
        >
          {busy
            ? "Starting…"
            : universe
              ? `Run ${runnableAgents} ${runnableAgents === 1 ? "agent" : "agents"} over ${
                  universes.find((u) => u.name === universe)?.label ?? universe
                }`
              : `Run ${runnableAgents} ${runnableAgents === 1 ? "agent" : "agents"} on ${markets
                  .map((m) => m.symbol)
                  .join(", ")}`}
        </button>

        {runs.length > 0 && <History runs={runs} onOpen={onOpen} />}
      </div>

      <InstrumentSearch
        open={searchOpen}
        onClose={() => setSearchOpen(false)}
        onPick={(match) => {
          if (!match.chartable) {
            setProblem(
              `${match.symbol} is a prediction market. You can chart it on the live page, but a contract that has already resolved cannot be backtested against honestly.`,
            );
            return;
          }
          setMarkets((prev) =>
            prev.some((m) => m.symbol === match.symbol) ? prev : [...prev, match].slice(0, 8),
          );
        }}
      />
    </div>
  );
}

function History({ runs, onOpen }: { runs: Session[]; onOpen: (id: string) => void }) {
  return (
    <div style={{ marginTop: 36 }}>
      <h2 className="label" style={{ color: "var(--ink-label)", margin: "0 0 10px" }}>
        Earlier runs
      </h2>
      <div style={{ display: "flex", flexDirection: "column", gap: 1 }}>
        {runs.map((r) => {
          const done = r.status === "done";
          return (
            <button
              key={r.id}
              onClick={() => done && onOpen(r.id)}
              disabled={!done}
              style={{
                display: "flex",
                alignItems: "center",
                gap: 12,
                padding: "9px 13px",
                background: "var(--ground-raised)",
                fontSize: 12.5,
                textAlign: "left",
                flexWrap: "wrap",
                opacity: done ? 1 : 0.65,
              }}
            >
              <span className="num" style={{ color: "var(--ink)", flex: "1 1 180px", minWidth: 0 }}>
                {(r.symbols ?? []).join(" · ") || "—"}
              </span>
              <Status status={r.status} error={r.error} />
              <span className="num" style={{ fontSize: 11, color: "var(--ink-faint)" }}>
                {relativeTime(new Date(r.created_at).getTime() * 1e6)}
              </span>
              {done && (
                <span style={{ color: "var(--amber)", fontSize: 11.5 }}>see results →</span>
              )}
            </button>
          );
        })}
      </div>
    </div>
  );
}

function Status({ status, error }: { status: string; error?: string }) {
  const colour =
    status === "done" ? "var(--green)" : status === "failed" ? "var(--red)" : "var(--ink-dim)";
  return (
    <span
      className="label"
      title={error || undefined}
      style={{ color: colour, border: `1px solid ${colour}`, borderRadius: 3, padding: "1px 6px", fontSize: 9 }}
    >
      {status === "done" ? "ready" : status}
    </span>
  );
}

function Step({ n, title, children }: { n: number; title: string; children: React.ReactNode }) {
  return (
    <section style={{ marginBottom: 26 }}>
      <h2 style={{ display: "flex", alignItems: "baseline", gap: 10, margin: "0 0 10px" }}>
        <span className="num" style={{ fontSize: 11, color: "var(--ink-faint)" }}>{n}</span>
        <span className="serif" style={{ fontSize: 19, color: "var(--ink)" }}>{title}</span>
      </h2>
      {children}
    </section>
  );
}

function Prompt({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        marginBottom: 10,
        padding: "9px 12px",
        borderLeft: "2px solid var(--amber)",
        background: "var(--ground-raised)",
        fontSize: 12.5,
        color: "var(--ink-muted)",
        lineHeight: 1.6,
      }}
    >
      {children}
    </div>
  );
}
