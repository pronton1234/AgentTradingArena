/**
 * Run a backtest, and see what has been run.
 *
 * The old version was a form: pick symbols, pick agents, pick an interval, type
 * a date. That is the right shape once you know what you are doing and a wall
 * when you do not. Now the common runs are one click each, and the form is
 * still there for anyone who wants it.
 */

import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { Instrument, Session } from "../api/types";
import { identityFor, STRATEGIES } from "../lib/agents";
import { relativeTime } from "../lib/format";

interface Preset {
  id: string;
  title: string;
  blurb: string;
  symbols: string[];
  from: string;
  interval: string;
}

/**
 * Three runs worth doing first. Each answers a different question, which is why
 * there are three rather than one.
 */
const PRESETS: Preset[] = [
  {
    id: "crypto",
    title: "Crypto, three years",
    blurb: "Bitcoin and Ethereum through the 2023–2026 run. The market that went up the most.",
    symbols: ["BTC-USD", "ETH-USD"],
    from: "2023-01-01",
    interval: "1d",
  },
  {
    id: "stocks",
    title: "Stocks, three years",
    blurb: "Apple, Nvidia and the S&P. Slower, and closed overnight and at weekends.",
    symbols: ["AAPL", "NVDA", "SPY"],
    from: "2023-01-01",
    interval: "1d",
  },
  {
    id: "mixed",
    title: "Both at once",
    blurb: "Crypto and stocks together, so agents choose between markets that behave differently.",
    symbols: ["BTC-USD", "ETH-USD", "AAPL", "SPY"],
    from: "2023-01-01",
    interval: "1d",
  },
];

interface Props {
  onOpen: (id: string) => void;
}

export function Backtests({ onOpen }: Props) {
  const [sessions, setSessions] = useState<Session[]>([]);
  const [instruments, setInstruments] = useState<Instrument[]>([]);
  const [running, setRunning] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [custom, setCustom] = useState(false);
  const [symbols, setSymbols] = useState<string[]>(["BTC-USD", "ETH-USD"]);
  const [strategies, setStrategies] = useState<string[]>(["momentum", "contrarian", "market_maker"]);
  const [from, setFrom] = useState("2023-01-01");

  const refresh = useCallback(() => {
    api.backtests(25).then(setSessions).catch((e) => setError(String(e.message ?? e)));
  }, []);

  useEffect(() => {
    refresh();
    api.instruments().then(setInstruments).catch(() => {});
    const id = window.setInterval(refresh, 2500);
    return () => window.clearInterval(id);
  }, [refresh]);

  const submit = async (body: {
    symbols: string[];
    from: string;
    interval: string;
    agents: string[];
  }, key: string) => {
    setError(null);
    setRunning(key);
    try {
      const session = await api.submitBacktest({
        symbols: body.symbols,
        interval: body.interval,
        from: body.from,
        starting_cash: 100_000,
        warmup_bars: 40,
        llm_every_n: 0,
        agents: body.agents.map((s) => ({ name: s, strategy: s })),
      });
      setSessions((prev) => [session, ...prev]);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setRunning(null);
    }
  };

  const toggle = (list: string[], value: string, set: (next: string[]) => void) =>
    set(list.includes(value) ? list.filter((v) => v !== value) : [...list, value]);

  return (
    <div style={{ overflowY: "auto", flexGrow: 1 }}>
      <div style={{ padding: "26px 26px 0", maxWidth: 1120 }}>
        <h2 className="serif" style={{ fontSize: 26, margin: 0 }}>
          Replay the agents against history
        </h2>
        <p style={{ fontSize: 13.5, color: "var(--ink-dim)", lineHeight: 1.6, marginTop: 10, maxWidth: "62ch" }}>
          The same agents, the same engine, the same costs — run over years of real prices in a few
          seconds. Buy-and-hold runs alongside as the bar to clear.
        </p>
      </div>

      {/* presets */}
      <div
        style={{
          display: "grid",
          gridTemplateColumns: "repeat(auto-fit, minmax(min(270px, 100%), 1fr))",
          gap: 1,
          background: "var(--rule-soft)",
          margin: "24px 26px 0",
          border: "1px solid var(--rule-soft)",
        }}
      >
        {PRESETS.map((preset) => (
          <button
            key={preset.id}
            onClick={() => submit({ ...preset, agents: ["momentum", "contrarian", "market_maker"] }, preset.id)}
            disabled={running !== null}
            style={{
              textAlign: "left",
              padding: "18px 20px",
              background: "var(--ground)",
              cursor: running ? "wait" : "pointer",
              minHeight: 128,
              display: "flex",
              flexDirection: "column",
              gap: 7,
            }}
          >
            <span style={{ fontSize: 14.5, fontWeight: 600 }}>{preset.title}</span>
            <span style={{ fontSize: 12, color: "var(--ink-dim)", lineHeight: 1.5, flexGrow: 1 }}>
              {preset.blurb}
            </span>
            <span
              className="label"
              style={{ color: running === preset.id ? "var(--ink-dim)" : "var(--amber)" }}
            >
              {running === preset.id ? "starting…" : "run it →"}
            </span>
          </button>
        ))}
      </div>

      {/* custom */}
      <div style={{ padding: "16px 26px 0" }}>
        <button onClick={() => setCustom((v) => !v)} className="label" style={{ color: "var(--ink-dim)" }}>
          {custom ? "− hide" : "+ choose markets and agents yourself"}
        </button>

        {custom && (
          <div style={{ marginTop: 16, display: "flex", flexWrap: "wrap", gap: 28, alignItems: "flex-end" }}>
            <Field label="markets">
              <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
                {instruments.map((inst) => (
                  <Chip
                    key={inst.symbol}
                    active={symbols.includes(inst.symbol)}
                    onClick={() => toggle(symbols, inst.symbol, setSymbols)}
                  >
                    {inst.symbol}
                  </Chip>
                ))}
              </div>
            </Field>

            <Field label="agents">
              <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
                {STRATEGIES.map((s) => (
                  <Chip key={s} active={strategies.includes(s)} onClick={() => toggle(strategies, s, setStrategies)}>
                    <span style={{ color: strategies.includes(s) ? identityFor(s).color : undefined }}>
                      {s.replace("_", " ")}
                    </span>
                  </Chip>
                ))}
              </div>
            </Field>

            <Field label="starting from">
              <input
                value={from}
                onChange={(e) => setFrom(e.target.value)}
                className="num"
                style={{
                  background: "var(--ground-inset)",
                  border: "1px solid var(--rule)",
                  color: "var(--ink)",
                  padding: "7px 10px",
                  fontSize: 13,
                  width: 130,
                }}
              />
            </Field>

            <button
              onClick={() => submit({ symbols, from, interval: "1d", agents: strategies }, "custom")}
              disabled={running !== null || symbols.length === 0 || strategies.length === 0}
              style={{
                padding: "9px 20px",
                background: symbols.length && strategies.length ? "var(--amber)" : "var(--rule)",
                color: symbols.length && strategies.length ? "var(--ground)" : "var(--ink-faint)",
                fontWeight: 600,
                fontSize: 11.5,
                letterSpacing: "0.08em",
                textTransform: "uppercase",
              }}
            >
              {running === "custom" ? "starting…" : "run"}
            </button>
          </div>
        )}

        {error && (
          <div
            style={{
              marginTop: 16,
              padding: "10px 12px",
              background: "var(--red-wash)",
              borderLeft: "2px solid var(--red)",
              fontSize: 12.5,
              color: "var(--ink-muted)",
              maxWidth: "70ch",
            }}
          >
            {error}
          </div>
        )}
      </div>

      {/* history */}
      <div style={{ padding: "34px 26px 40px" }}>
        <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 14 }}>
          <span className="serif" style={{ fontSize: 19 }}>
            Finished runs
          </span>
          <span className="label">newest first</span>
        </div>

        {sessions.length === 0 ? (
          <div style={{ color: "var(--ink-dim)", fontSize: 12.5 }}>
            Nothing yet — pick one above and it will appear here in a few seconds.
          </div>
        ) : (
          sessions.map((session) => {
            const done = session.status === "done";
            return (
              <button
                key={session.id}
                onClick={() => done && onOpen(session.id)}
                style={{
                  display: "grid",
                  gridTemplateColumns: "minmax(0, 1fr) 200px 120px 90px",
                  alignItems: "center",
                  gap: 14,
                  width: "100%",
                  textAlign: "left",
                  padding: "14px 0",
                  borderBottom: "1px solid var(--rule-soft)",
                  cursor: done ? "pointer" : "default",
                }}
              >
                <div style={{ minWidth: 0 }}>
                  <div style={{ fontSize: 13.5, fontWeight: 600 }}>{session.symbols.join(" · ") || "—"}</div>
                  <div className="num" style={{ fontSize: 10, color: "var(--ink-faint)", marginTop: 3 }}>
                    ${session.starting_cash.toLocaleString("en-US")} each
                  </div>
                </div>

                <div>
                  {session.status === "running" ? (
                    <>
                      <div style={{ height: 3, background: "var(--rule)" }}>
                        <div
                          style={{
                            width: `${Math.round(session.progress * 100)}%`,
                            height: 3,
                            background: "var(--amber)",
                            transition: "width 400ms linear",
                          }}
                        />
                      </div>
                      <div className="num" style={{ fontSize: 10, color: "var(--ink-dim)", marginTop: 5 }}>
                        replaying · {Math.round(session.progress * 100)}%
                      </div>
                    </>
                  ) : (
                    <span
                      style={{
                        fontSize: 9,
                        letterSpacing: "0.1em",
                        padding: "3px 7px",
                        color: done ? "var(--green)" : session.status === "failed" ? "var(--red)" : "var(--ink-dim)",
                        border: `1px solid ${done ? "#2d4f3f" : session.status === "failed" ? "#55302a" : "var(--rule)"}`,
                      }}
                    >
                      {done ? "READY" : session.status.toUpperCase()}
                    </span>
                  )}
                </div>

                <div className="num" style={{ fontSize: 11, color: "var(--ink-dim)" }}>
                  {relativeTime(new Date(session.created_at).getTime() * 1_000_000)}
                </div>

                <div style={{ textAlign: "right", fontSize: 12, color: done ? "var(--amber)" : "var(--ink-faint)" }}>
                  {done ? "see results →" : session.error ? "failed" : ""}
                </div>
              </button>
            );
          })
        )}
      </div>
    </div>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <div className="label" style={{ marginBottom: 8 }}>
        {label}
      </div>
      {children}
    </div>
  );
}

function Chip({ active, onClick, children }: { active: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      onClick={onClick}
      className="num"
      style={{
        fontSize: 11,
        padding: "5px 10px",
        border: `1px solid ${active ? "var(--amber)" : "var(--rule)"}`,
        color: active ? "var(--amber)" : "var(--ink-dim)",
        background: active ? "var(--amber-wash)" : "transparent",
      }}
    >
      {children}
    </button>
  );
}
