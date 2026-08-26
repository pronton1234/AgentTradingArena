/**
 * Why each agent did what it did.
 *
 * This is the panel people actually read, so it is written for reading. Each
 * entry names the agent, states its view in one line, and shows what it tried —
 * with anything the platform refused sitting in the same card rather than in a
 * separate errors view nobody opens. Watching an agent argue itself into a
 * trade and then be told no is the most legible thing this system does.
 */

import type { ReasoningEvent } from "../api/types";
import { identityFor, shortModel } from "../lib/agents";
import { latency, relativeTime } from "../lib/format";
import { TERMS, Tooltip } from "./Tooltip";

interface Props {
  events: ReasoningEvent[];
  filterAgent?: number;
}

function safe<T>(v: T[] | null | undefined): T[] {
  return Array.isArray(v) ? v : [];
}

/** Turn an action label into something a person reads. */
function readable(action: string): { text: string; tone: "buy" | "sell" | "quiet" } {
  const cancel = action.match(/^cancel #(\d+)/);
  if (cancel) return { text: "pulled an earlier order", tone: "quiet" };
  if (action === "hold") return { text: "did nothing", tone: "quiet" };
  if (action.startsWith("note:")) return { text: `noted: ${action.slice(5).trim()}`, tone: "quiet" };

  // "buy 0.0745 BTC-USD (limit @ 78766.45)"
  const order = action.match(/^(buy|sell)\s+([\d.]+)\s+(\S+)\s*\((\w+)(?:\s*@\s*([\d.]+))?\)/);
  if (order) {
    const [, side, qty, symbol, kind, at] = order;
    const verb = side === "buy" ? "bought" : "sold";
    const how = kind === "limit" && at ? ` at ${Number(at).toLocaleString("en-US", { maximumFractionDigits: 2 })} or better` : " at market";
    return { text: `${verb} ${qty} ${symbol}${how}`, tone: side === "buy" ? "buy" : "sell" };
  }
  return { text: action, tone: "quiet" };
}

export function ReasoningFeed({ events, filterAgent }: Props) {
  const shown = filterAgent ? events.filter((e) => e.agent_id === filterAgent) : events;

  if (shown.length === 0) {
    return (
      <div style={{ padding: "18px 0", color: "var(--ink-dim)", fontSize: 12.5, lineHeight: 1.6 }}>
        Nothing yet. Each agent explains itself here every time it looks at the market — whether it
        trades or not.
      </div>
    );
  }

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 18 }}>
      {shown.map((event, i) => {
        const identity = identityFor(inferStrategy(event));
        const rejections = safe(event.rejections);
        const actions = safe(event.actions);
        const refused = rejections.length > 0;
        const orders = actions.map(readable).filter((a) => a.tone !== "quiet");

        return (
          <article key={event.id ?? `${event.agent_id}-${event.tick}-${i}`}>
            <header style={{ display: "flex", alignItems: "center", gap: 9, marginBottom: 7 }}>
              <span
                aria-hidden="true"
                style={{
                  width: 22,
                  height: 22,
                  flexShrink: 0,
                  display: "grid",
                  placeItems: "center",
                  border: `1px solid ${identity.color}`,
                  color: identity.color,
                  fontFamily: "var(--mono)",
                  fontSize: 8.5,
                  fontWeight: 600,
                }}
              >
                {identity.initials}
              </span>
              <span style={{ fontSize: 12.5, fontWeight: 600, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis" }}>
                {event.agent_name}
              </span>
              <span style={{ flexGrow: 1 }} />
              {event.used_llm && (
                <span
                  className="num"
                  title="A language model reviewed this decision"
                  style={{ fontSize: 9.5, padding: "2px 6px", background: "var(--amber-wash)", color: "var(--amber)" }}
                >
                  <Tooltip term={TERMS.llm}>{shortModel(event.model) || "reviewed"}</Tooltip>
                </span>
              )}
              <span className="num" style={{ fontSize: 10, color: "var(--ink-faint)", whiteSpace: "nowrap" }}>
                {relativeTime(event.ts)}
              </span>
            </header>

            <div style={{ paddingLeft: 31 }}>
              <p style={{ fontSize: 13.5, lineHeight: 1.45, margin: 0 }}>{event.thesis || "—"}</p>
              {event.explanation && (
                <p style={{ fontSize: 12.5, lineHeight: 1.55, color: "var(--ink-dim)", margin: "6px 0 0" }}>
                  {event.explanation}
                </p>
              )}

              {orders.length > 0 && (
                <ul style={{ listStyle: "none", padding: 0, margin: "10px 0 0", display: "flex", flexDirection: "column", gap: 4 }}>
                  {orders.map((a, j) => (
                    <li key={j} style={{ display: "flex", alignItems: "baseline", gap: 7, fontSize: 12 }}>
                      <span aria-hidden="true" style={{ color: a.tone === "buy" ? "var(--green)" : "var(--red)", fontSize: 9 }}>
                        {a.tone === "buy" ? "▲" : "▼"}
                      </span>
                      <span className="num" style={{ color: "var(--ink-muted)" }}>{a.text}</span>
                    </li>
                  ))}
                </ul>
              )}

              {refused && (
                <div
                  style={{
                    marginTop: 10,
                    padding: "8px 10px",
                    background: "var(--red-wash)",
                    borderLeft: "2px solid var(--red)",
                  }}
                >
                  <div className="label" style={{ color: "var(--red)", marginBottom: 4 }}>
                    the platform said no
                  </div>
                  {rejections.map((reason, j) => (
                    <div key={j} style={{ fontSize: 11.5, color: "var(--ink-muted)", lineHeight: 1.5 }}>
                      {reason}
                    </div>
                  ))}
                </div>
              )}

              {orders.length === 0 && !refused && (
                <div style={{ fontSize: 11.5, color: "var(--ink-faint)", marginTop: 8 }}>
                  stayed out · {latency(event.latency_ms)} to decide
                </div>
              )}
            </div>
          </article>
        );
      })}
    </div>
  );
}

/** The feed carries a name and a decided_by, not a strategy; recover it. */
function inferStrategy(event: ReasoningEvent): string {
  const from = event.decided_by.split(":")[0] ?? "";
  if (from && from !== "llm_review" && from !== "platform" && from !== "risk") return from;
  const name = event.agent_name.toLowerCase();
  if (name.includes("momentum")) return "momentum";
  if (name.includes("contrarian")) return "contrarian";
  if (name.includes("maker")) return "market_maker";
  if (name.includes("event")) return "event_binary";
  return "";
}
