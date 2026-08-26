/**
 * The live reasoning feed.
 *
 * The point of this panel is that you can watch an agent argue itself into a
 * trade and then watch the platform refuse it. Rejections therefore appear in
 * the same stream as the reasoning, in the same card, rather than in a separate
 * "errors" view nobody opens — server-side risk enforcement should be legible,
 * not invisible.
 */

import type { ReasoningEvent } from "../api/types";
import { latency, relativeTime } from "../lib/format";

interface Props {
  events: ReasoningEvent[];
  maxHeight?: number | string;
  filterAgent?: number;
}

/** Lists from the wire are always lists — but one malformed event should cost
 *  that event, not the whole feed. */
function safe<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : [];
}

function accentFor(event: ReasoningEvent): string {
  if (safe(event.rejections).length > 0) return "var(--red)";
  if (event.decided_by === "risk") return "var(--red)";
  const actions = safe(event.actions);
  const traded = actions.some((a) => a.startsWith("buy") || a.startsWith("sell"));
  if (!traded) return "var(--rule)";
  return actions.some((a) => a.startsWith("buy")) ? "var(--green)" : "var(--red)";
}

function chipStyle(kind: "buy" | "sell" | "reject" | "neutral" | "amber") {
  const palette = {
    buy: { background: "var(--green-wash)", color: "var(--green)" },
    sell: { background: "var(--red-wash)", color: "var(--red)" },
    reject: { background: "var(--red-wash)", color: "var(--red)" },
    amber: { background: "var(--amber-wash)", color: "var(--amber)" },
    neutral: { background: "var(--neutral-wash)", color: "var(--ink-muted)" },
  }[kind];
  return {
    ...palette,
    fontSize: 10,
    padding: "2px 6px",
    whiteSpace: "nowrap" as const,
  };
}

export function ReasoningFeed({ events, maxHeight = "100%", filterAgent }: Props) {
  const shown = filterAgent ? events.filter((e) => e.agent_id === filterAgent) : events;

  if (shown.length === 0) {
    return (
      <div style={{ padding: "24px 0", color: "var(--ink-faint)", fontSize: 12 }}>
        no decisions yet — agents need a few intervals of history before their indicators form
      </div>
    );
  }

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 13, maxHeight, overflowY: "auto" }}>
      {shown.map((event, i) => (
        <div
          key={event.id ?? `${event.agent_id}-${event.tick}-${i}`}
          style={{ borderLeft: `2px solid ${accentFor(event)}`, paddingLeft: 11 }}
        >
          <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", marginBottom: 4 }}>
            <span style={{ fontSize: 11, fontWeight: 600 }}>{event.agent_name}</span>
            <span className="num" style={{ fontSize: 10, color: "var(--ink-faint)" }}>
              {latency(event.latency_ms)} · {relativeTime(event.ts)}
            </span>
          </div>

          <div style={{ fontSize: 12, lineHeight: 1.45, marginBottom: 5 }}>{event.thesis || "—"}</div>

          {event.explanation && (
            <div style={{ fontSize: 11, lineHeight: 1.5, color: "var(--ink-dim)" }}>{event.explanation}</div>
          )}

          <div style={{ display: "flex", gap: 5, marginTop: 7, flexWrap: "wrap" }}>
            {safe(event.actions).map((action, j) => {
              const kind = action.startsWith("buy")
                ? "buy"
                : action.startsWith("sell")
                  ? "sell"
                  : "neutral";
              return (
                <span key={`a${j}`} className="num" style={chipStyle(kind)}>
                  {action}
                </span>
              );
            })}
            {safe(event.rejections).map((reason, j) => (
              <span key={`r${j}`} className="num" style={chipStyle("reject")} title={reason}>
                REFUSED · {reason.length > 44 ? `${reason.slice(0, 44)}…` : reason}
              </span>
            ))}
            {event.used_llm && event.model && (
              <span className="num" style={chipStyle("amber")}>
                {event.model}
              </span>
            )}
          </div>
        </div>
      ))}
    </div>
  );
}
