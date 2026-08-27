/**
 * What the agent knew when it traded.
 *
 * The most common thing said about a system like this is "the AI decided" —
 * which explains nothing and can't be checked. This shows the trade, the
 * reasoning the agent published for it, the signals it was reading, and what
 * the platform did with the order. If a decision looks wrong, this is where
 * you find out whether the agent was wrong or the data was.
 *
 * Everything here is recorded at the moment of the decision, not reconstructed
 * afterwards — which is why it can be trusted as evidence rather than as a
 * plausible story told later.
 */

import { useEffect } from "react";
import { money, percent, qty as fmtQty } from "../lib/format";
import type { Fill, ReasoningEvent } from "../api/types";

export function AgentXray({
  fill,
  event,
  onClose,
}: {
  fill: Fill;
  event?: ReasoningEvent;
  onClose: () => void;
}) {
  // Escape closes it. A modal that traps you is worse than no modal.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const buy = fill.side === "buy";
  const notional = fill.qty * fill.price;

  return (
    <div
      onClick={onClose}
      role="dialog"
      aria-modal="true"
      aria-label="What the agent saw"
      style={{
        position: "fixed",
        inset: 0,
        background: "rgba(0,0,0,0.6)",
        display: "grid",
        placeItems: "center",
        padding: 20,
        zIndex: 50,
      }}
    >
      <div
        onClick={(e) => e.stopPropagation()}
        style={{
          background: "var(--ground-raised)",
          border: "1px solid var(--rule)",
          borderRadius: 8,
          width: "min(640px, 100%)",
          maxHeight: "86vh",
          overflow: "auto",
          boxShadow: "0 20px 60px rgba(0,0,0,0.6)",
        }}
      >
        <header
          style={{
            display: "flex",
            alignItems: "center",
            gap: 12,
            padding: "13px 16px",
            borderBottom: "1px solid var(--rule-soft)",
            position: "sticky",
            top: 0,
            background: "var(--ground-raised)",
          }}
        >
          <span
            className="label"
            style={{ color: buy ? "var(--green)" : "var(--red)", fontSize: 10 }}
          >
            {buy ? "bought" : "sold"}
          </span>
          <span className="num" style={{ color: "var(--ink)", fontSize: 14 }}>
            {fmtQty(fill.qty)} {fill.symbol}
          </span>
          <span className="num" style={{ color: "var(--ink-dim)", fontSize: 12.5 }}>
            @ {money(fill.price, fill.price < 10 ? 4 : 2)}
          </span>
          <span style={{ flex: 1 }} />
          <button onClick={onClose} aria-label="Close" style={{ color: "var(--ink-dim)", fontSize: 16 }}>
            ×
          </button>
        </header>

        <div style={{ padding: 16 }}>
          <Row label="when">
            {new Date(fill.ts / 1e6).toLocaleString(undefined, {
              dateStyle: "medium",
              timeStyle: "medium",
            })}
          </Row>
          <Row label="notional">{money(notional, 2)}</Row>
          <Row label="fee">{money(fill.fee, 4)}</Row>
          {fill.realized_pnl !== 0 && (
            <Row label="realised">
              <span style={{ color: fill.realized_pnl >= 0 ? "var(--green)" : "var(--red)" }}>
                {money(fill.realized_pnl, 2)}
              </span>
            </Row>
          )}
          {fill.vs_agent && (
            <Row label="counterparty">
              <span style={{ color: "var(--amber)" }}>
                another agent — not the seeded book
              </span>
            </Row>
          )}

          {event ? (
            <>
              <Divider>What it was thinking</Divider>
              <p style={{ margin: "0 0 8px", color: "var(--ink)", fontSize: 14, lineHeight: 1.55 }}>
                {event.thesis || "—"}
              </p>
              {event.explanation && (
                <p
                  style={{
                    margin: "0 0 12px",
                    color: "var(--ink-muted)",
                    fontSize: 12.5,
                    lineHeight: 1.65,
                  }}
                >
                  {event.explanation}
                </p>
              )}

              <div style={{ display: "flex", gap: 16, flexWrap: "wrap", marginBottom: 4 }}>
                {event.confidence > 0 && (
                  <Small label="confidence">{percent(event.confidence, 0)}</Small>
                )}
                <Small label="decided by">{event.decided_by || "—"}</Small>
                {event.used_llm && <Small label="model">{event.model || "an LLM"}</Small>}
                {event.latency_ms > 0 && (
                  <Small label="took">{Math.round(event.latency_ms)}ms</Small>
                )}
              </div>

              {event.signals && Object.keys(event.signals).length > 0 && (
                <>
                  <Divider>What it was reading</Divider>
                  <Signals signals={event.signals} />
                </>
              )}

              {event.rejections?.length > 0 && (
                <>
                  <Divider>What the platform refused</Divider>
                  {event.rejections.map((r, i) => (
                    <div
                      key={i}
                      style={{
                        padding: "7px 10px",
                        marginBottom: 4,
                        background: "var(--red-wash)",
                        borderRadius: 3,
                        color: "var(--red)",
                        fontFamily: "var(--mono)",
                        fontSize: 11,
                        lineHeight: 1.5,
                      }}
                    >
                      {r}
                    </div>
                  ))}
                </>
              )}
            </>
          ) : (
            <>
              <Divider>What it was thinking</Divider>
              <p style={{ margin: 0, color: "var(--ink-faint)", fontSize: 12.5, lineHeight: 1.6 }}>
                The reasoning for this trade is no longer in the feed. The arena keeps the most
                recent decisions in memory; older ones are in the session record.
              </p>
            </>
          )}
        </div>
      </div>
    </div>
  );
}

/**
 * The indicator values the agent had in front of it.
 *
 * Rendered as a grid rather than raw JSON: these are the actual inputs to the
 * decision, and somebody checking whether an agent was reasonable needs to
 * read them, not parse them.
 */
function Signals({ signals }: { signals: Record<string, unknown> }) {
  const entries = Object.entries(signals).filter(([, v]) => v !== null && v !== undefined);
  return (
    <div
      style={{
        display: "grid",
        gridTemplateColumns: "repeat(auto-fill, minmax(min(150px, 100%), 1fr))",
        gap: 1,
      }}
    >
      {entries.map(([key, value]) => (
        <div
          key={key}
          style={{
            padding: "6px 9px",
            background: "var(--ground-inset)",
            fontSize: 11.5,
            minWidth: 0,
          }}
        >
          <div className="label" style={{ color: "var(--ink-faint)", fontSize: 9.5 }}>
            {key.replace(/_/g, " ")}
          </div>
          <div
            className="num"
            style={{
              color: "var(--ink)",
              marginTop: 2,
              overflow: "hidden",
              textOverflow: "ellipsis",
              whiteSpace: "nowrap",
            }}
          >
            {render(value)}
          </div>
        </div>
      ))}
    </div>
  );
}

function render(value: unknown): string {
  if (typeof value === "number") {
    if (!Number.isFinite(value)) return "—";
    return Math.abs(value) >= 1000
      ? value.toLocaleString(undefined, { maximumFractionDigits: 2 })
      : String(Number(value.toFixed(4)));
  }
  if (typeof value === "boolean") return value ? "yes" : "no";
  if (typeof value === "string") return value;
  return JSON.stringify(value);
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div style={{ display: "flex", gap: 12, padding: "4px 0", fontSize: 12.5 }}>
      <span className="label" style={{ color: "var(--ink-faint)", minWidth: 96 }}>
        {label}
      </span>
      <span className="num" style={{ color: "var(--ink-muted)" }}>{children}</span>
    </div>
  );
}

function Small({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <div className="label" style={{ color: "var(--ink-faint)", fontSize: 9.5 }}>{label}</div>
      <div className="num" style={{ color: "var(--ink-muted)", fontSize: 12 }}>{children}</div>
    </div>
  );
}

function Divider({ children }: { children: React.ReactNode }) {
  return (
    <div
      className="label"
      style={{
        color: "var(--ink-label)",
        marginTop: 16,
        marginBottom: 8,
        paddingTop: 10,
        borderTop: "1px solid var(--rule-soft)",
      }}
    >
      {children}
    </div>
  );
}
