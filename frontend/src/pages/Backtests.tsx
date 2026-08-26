/** Submit a backtest and watch the queue. */

import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { Instrument, Session } from "../api/types";
import { relativeTime } from "../lib/format";

const STRATEGIES = ["momentum", "contrarian", "market_maker", "event_binary"] as const;

interface Props {
  onOpen: (id: string) => void;
}

export function Backtests({ onOpen }: Props) {
  const [sessions, setSessions] = useState<Session[]>([]);
  const [instruments, setInstruments] = useState<Instrument[]>([]);
  const [symbols, setSymbols] = useState<string[]>(["BTC-USD", "ETH-USD"]);
  const [strategies, setStrategies] = useState<string[]>(["momentum", "contrarian", "market_maker"]);
  const [from, setFrom] = useState("2023-01-01");
  const [interval, setInterval_] = useState("1d");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const refresh = useCallback(() => {
    api.backtests(25).then(setSessions).catch((e) => setError(String(e.message ?? e)));
  }, []);

  useEffect(() => {
    refresh();
    api.instruments().then(setInstruments).catch(() => {});
    // Poll while anything is in flight so progress advances without a reload.
    const id = window.setInterval(refresh, 2500);
    return () => window.clearInterval(id);
  }, [refresh]);

  const toggle = (list: string[], value: string, set: (next: string[]) => void) => {
    set(list.includes(value) ? list.filter((v) => v !== value) : [...list, value]);
  };

  const submit = async () => {
    setError(null);
    setSubmitting(true);
    try {
      const session = await api.submitBacktest({
        symbols,
        interval,
        from,
        starting_cash: 100_000,
        warmup_bars: 40,
        llm_every_n: 0,
        agents: strategies.map((s) => ({ name: s, strategy: s })),
      });
      setSessions((prev) => [session, ...prev]);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div style={{ display: "grid", gridTemplateColumns: "380px minmax(0, 1fr)", flexGrow: 1, minHeight: 0 }}>
      {/* submit */}
      <div style={{ padding: "22px 24px", borderRight: "1px solid var(--rule)", overflowY: "auto" }}>
        <div className="serif" style={{ fontSize: 19, marginBottom: 4 }}>
          New backtest
        </div>
        <div style={{ fontSize: 12, color: "var(--ink-dim)", lineHeight: 1.55, marginBottom: 20 }}>
          Replays real historical bars through the same engine the live arena uses, with the same fill
          model. Buy-and-hold runs alongside on identical fills.
        </div>

        <Field label="instruments">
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
                {s}
              </Chip>
            ))}
          </div>
        </Field>

        <Field label="interval">
          <div style={{ display: "flex", gap: 6 }}>
            {["1d", "1h"].map((i) => (
              <Chip key={i} active={interval === i} onClick={() => setInterval_(i)}>
                {i}
              </Chip>
            ))}
          </div>
        </Field>

        <Field label="from">
          <input
            value={from}
            onChange={(e) => setFrom(e.target.value)}
            placeholder="2023-01-01"
            className="num"
            style={{
              width: "100%",
              background: "var(--ground-inset)",
              border: "1px solid var(--rule)",
              color: "var(--ink)",
              padding: "8px 10px",
              fontSize: 13,
            }}
          />
        </Field>

        <button
          onClick={submit}
          disabled={submitting || symbols.length === 0 || strategies.length === 0}
          style={{
            width: "100%",
            marginTop: 8,
            padding: "11px 0",
            background: symbols.length && strategies.length ? "var(--amber)" : "var(--rule)",
            color: symbols.length && strategies.length ? "var(--ground)" : "var(--ink-faint)",
            fontWeight: 600,
            fontSize: 12,
            letterSpacing: "0.08em",
            textTransform: "uppercase",
            cursor: submitting ? "wait" : "pointer",
          }}
        >
          {submitting ? "queueing…" : "run backtest"}
        </button>

        {error && (
          <div
            style={{
              marginTop: 14,
              padding: "10px 12px",
              background: "var(--red-wash)",
              borderLeft: "2px solid var(--red)",
              fontSize: 12,
              color: "var(--ink-muted)",
              lineHeight: 1.5,
            }}
          >
            {error}
          </div>
        )}
      </div>

      {/* history */}
      <div style={{ padding: "22px 26px", overflowY: "auto" }}>
        <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 16 }}>
          <span className="serif" style={{ fontSize: 19 }}>
            Runs
          </span>
          <span className="label">newest first</span>
        </div>

        {sessions.length === 0 ? (
          <div style={{ color: "var(--ink-faint)", fontSize: 12 }}>nothing has been run yet</div>
        ) : (
          sessions.map((session) => (
            <button
              key={session.id}
              onClick={() => session.status === "done" && onOpen(session.id)}
              style={{
                display: "grid",
                gridTemplateColumns: "minmax(0, 1fr) 180px 130px 110px",
                alignItems: "center",
                width: "100%",
                textAlign: "left",
                padding: "13px 0",
                borderBottom: "1px solid var(--rule-soft)",
                cursor: session.status === "done" ? "pointer" : "default",
              }}
            >
              <div style={{ minWidth: 0 }}>
                <div style={{ fontSize: 13, fontWeight: 600 }}>{session.symbols.join(" · ") || "—"}</div>
                <div className="num" style={{ fontSize: 10, color: "var(--ink-faint)", marginTop: 3 }}>
                  {session.id}
                </div>
              </div>

              <div>
                {session.status === "running" ? (
                  <div>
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
                      {Math.round(session.progress * 100)}% replayed
                    </div>
                  </div>
                ) : (
                  <span
                    style={{
                      fontSize: 9,
                      letterSpacing: "0.1em",
                      padding: "3px 7px",
                      color: statusColor(session.status),
                      border: `1px solid ${statusBorder(session.status)}`,
                    }}
                  >
                    {session.status.toUpperCase()}
                  </span>
                )}
              </div>

              <div className="num" style={{ fontSize: 11, color: "var(--ink-dim)" }}>
                {relativeTime(new Date(session.created_at).getTime() * 1_000_000)}
              </div>

              <div style={{ textAlign: "right", fontSize: 11, color: "var(--amber)" }}>
                {session.status === "done" ? "open →" : session.error ? "failed" : ""}
              </div>
            </button>
          ))
        )}
      </div>
    </div>
  );
}

function statusColor(status: string): string {
  return status === "done" ? "var(--green)" : status === "failed" ? "var(--red)" : "var(--ink-dim)";
}
function statusBorder(status: string): string {
  return status === "done" ? "#2d4f3f" : status === "failed" ? "#55302a" : "var(--rule)";
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div style={{ marginBottom: 18 }}>
      <div className="label" style={{ marginBottom: 8 }}>
        {label}
      </div>
      {children}
    </div>
  );
}

function Chip({
  active,
  onClick,
  children,
}: {
  active: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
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
