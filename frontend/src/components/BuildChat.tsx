/**
 * The conversation that builds an agent.
 *
 * The first message describes the agent and generates it. Every message after
 * that edits what is already there — "now add a stop loss at 8%" changes the
 * exit and leaves everything else alone. That distinction is the whole feature:
 * somebody twenty exchanges in has made twenty decisions, and regenerating from
 * scratch each turn would quietly undo all of them.
 *
 * The transcript shows what the editor said it changed, and whether the result
 * actually ran. A revision can explain itself perfectly and still leave the
 * module broken, and hiding that behind a green tick would waste the next
 * twenty minutes.
 */

import { useEffect, useRef, useState } from "react";
import type { BuildTurn } from "../api/types";

export function BuildChat({
  turns,
  busy,
  hasAgent,
  disabled,
  onSend,
}: {
  turns: BuildTurn[];
  busy: boolean;
  /** False before anything has been generated: the first message is different. */
  hasAgent: boolean;
  disabled?: boolean;
  onSend: (message: string) => void;
}) {
  const [draft, setDraft] = useState("");
  const foot = useRef<HTMLDivElement>(null);

  // Follow the conversation as it grows, the way a chat should.
  useEffect(() => {
    foot.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [turns.length, busy]);

  const send = () => {
    const text = draft.trim();
    if (!text || busy || disabled) return;
    onSend(text);
    setDraft("");
  };

  return (
    <div style={{ display: "flex", flexDirection: "column", height: "100%", minHeight: 0 }}>
      <div style={{ flex: 1, overflowY: "auto", padding: "14px 14px 4px", minHeight: 0 }}>
        {turns.length === 0 && <Opening />}

        {turns.map((turn, i) => (
          <Bubble key={i} turn={turn} />
        ))}

        {busy && (
          <div style={{ display: "flex", gap: 7, alignItems: "center", margin: "10px 0", fontSize: 12.5, color: "var(--ink-dim)" }}>
            <Dots />
            {hasAgent ? "Editing the agent…" : "Writing the agent…"}
          </div>
        )}
        <div ref={foot} />
      </div>

      <div style={{ borderTop: "1px solid var(--rule-soft)", padding: 10 }}>
        <textarea
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            // Enter sends, shift-enter breaks the line. A multi-line strategy
            // description is common enough that the reverse would be wrong.
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              send();
            }
          }}
          rows={3}
          disabled={disabled}
          placeholder={
            hasAgent
              ? "What should change? “Exit if it drops 8% from my entry”"
              : "Describe the agent. Be specific about when it buys, when it sells, and what it does on a quiet day."
          }
          style={{
            width: "100%",
            resize: "none",
            background: "var(--ground-inset)",
            border: "1px solid var(--rule)",
            borderRadius: 7,
            color: "var(--ink)",
            padding: "9px 11px",
            fontSize: 13,
            lineHeight: 1.55,
            fontFamily: "var(--sans)",
          }}
        />
        <div style={{ display: "flex", alignItems: "center", gap: 8, marginTop: 7 }}>
          <button
            onClick={send}
            disabled={busy || disabled || !draft.trim()}
            style={{
              padding: "7px 15px",
              borderRadius: 6,
              border: "none",
              fontSize: 13,
              fontWeight: 600,
              background: draft.trim() && !busy ? "var(--amber)" : "var(--ground-inset)",
              color: draft.trim() && !busy ? "var(--ground)" : "var(--ink-faint)",
            }}
          >
            {hasAgent ? "Change it" : "Build it"}
          </button>
          <span style={{ fontSize: 11, color: "var(--ink-faint)" }}>
            Enter to send · Shift+Enter for a new line
          </span>
        </div>
      </div>
    </div>
  );
}

function Opening() {
  return (
    <div style={{ fontSize: 13, lineHeight: 1.7, color: "var(--ink-dim)" }}>
      <p style={{ margin: "0 0 10px" }}>
        Describe the agent you want and it gets written as a real LangGraph module — the graph on
        the right is the one that will actually run.
      </p>
      <p style={{ margin: "0 0 10px" }}>
        After that, just say what should change. Each message edits the agent rather than starting
        over, so the decisions you have already made stay made.
      </p>
      <p style={{ margin: 0, color: "var(--ink-faint)" }}>
        Try: &ldquo;Buy when the 20-day average crosses above the 50-day and RSI is under 70. Sell
        on the reverse cross. Never hold more than one position.&rdquo;
      </p>
    </div>
  );
}

function Bubble({ turn }: { turn: BuildTurn }) {
  const mine = turn.role === "user";
  return (
    <div
      style={{
        display: "flex",
        justifyContent: mine ? "flex-end" : "flex-start",
        margin: "0 0 10px",
      }}
    >
      <div
        style={{
          maxWidth: "88%",
          padding: "8px 11px",
          borderRadius: 9,
          fontSize: 12.5,
          lineHeight: 1.6,
          background: mine ? "var(--ground-float)" : "transparent",
          border: mine ? "1px solid var(--rule-soft)" : "none",
          color: mine ? "var(--ink)" : "var(--ink-muted)",
          paddingLeft: mine ? 11 : 0,
        }}
      >
        {turn.content}
        {turn.role === "assistant" && turn.ok === false && (
          <div
            style={{
              marginTop: 6,
              fontSize: 11.5,
              color: turn.failed ? "var(--red)" : "var(--amber)",
            }}
          >
            {turn.failed
              ? "That edit did not go through."
              : "The change was made, but the agent does not run yet — see the error below the code."}
          </div>
        )}
      </div>
    </div>
  );
}

function Dots() {
  return (
    <span style={{ display: "inline-flex", gap: 3 }}>
      {[0, 1, 2].map((i) => (
        <span
          key={i}
          style={{
            width: 4,
            height: 4,
            borderRadius: "50%",
            background: "var(--amber)",
            animation: `buildpulse 1.1s ${i * 0.15}s infinite ease-in-out`,
          }}
        />
      ))}
      <style>{`@keyframes buildpulse{0%,80%,100%{opacity:.25}40%{opacity:1}}`}</style>
    </span>
  );
}
