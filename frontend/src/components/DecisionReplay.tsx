/**
 * Watching an agent decide, bar by bar.
 *
 * A backtest computes in seconds and hands back a number. That number is the
 * least interesting thing it produced: the run also contains every symbol the
 * agent looked at, every one it chose, and what it said at the moment it chose.
 * Reading that as a wall of text after the fact is nobody's idea of insight —
 * played back against the equity curve it is the whole story.
 *
 * The recording is already in memory, so scrubbing backwards costs exactly what
 * playing forwards does.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import {
  SPEEDS,
  advance,
  buildRunTimeline,
  frameInterval,
  selectionAt,
  type RunAgent,
  type Speed,
} from "../lib/replay";
import { Chart } from "./Chart";
import { ReasoningFeed } from "./ReasoningFeed";
import { money, percent } from "../lib/format";
import type { AgentResult } from "../api/types";

export function DecisionReplay({
  agents,
  baseline,
  startingCash,
  height = 220,
}: {
  agents: RunAgent[];
  baseline?: AgentResult;
  startingCash: number;
  height?: number;
}) {
  const timeline = useMemo(() => buildRunTimeline(agents, baseline), [agents, baseline]);
  const total = timeline.frames.length;

  // Start at the end. Somebody arriving at a finished run wants the result
  // first and the story second; anybody who wants the story will press play.
  const [frame, setFrame] = useState(Math.max(0, total - 1));
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState<Speed>(2);

  useEffect(() => setFrame(Math.max(0, total - 1)), [total]);

  // requestAnimationFrame with an elapsed-time accumulator rather than
  // setInterval: a background tab throttles timers, and a replay that silently
  // runs at a different speed when you look away is worse than one that pauses.
  const owed = useRef(0);
  const last = useRef(0);
  useEffect(() => {
    if (!playing || total === 0) return;
    let raf = 0;
    last.current = performance.now();
    owed.current = 0;

    const tick = (now: number) => {
      owed.current += now - last.current;
      last.current = now;
      const { bars, remainder } = advance(owed.current, frameInterval(speed));
      owed.current = remainder;
      if (bars > 0) {
        setFrame((f) => {
          const next = f + bars;
          if (next >= total - 1) {
            setPlaying(false);
            return total - 1;
          }
          return next;
        });
      }
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [playing, speed, total]);

  if (total === 0) {
    return (
      <div style={{ fontSize: 12.5, color: "var(--ink-dim)", padding: "18px 0" }}>
        This run recorded no bars.
      </div>
    );
  }

  const current = timeline.frames[Math.min(frame, total - 1)]!;
  const series = agents.map((a, i) => ({
    key: String(a.id),
    label: a.label,
    color: a.color,
    // Only up to the current frame: the chart draws the run as far as it has
    // been watched, so the line grows with the story rather than giving away
    // the ending.
    points: timeline.frames.slice(0, frame + 1).map((f) => ({ x: f.ts / 1e6, y: f.equity[i]! })),
  }));
  if (baseline) {
    series.push({
      key: "hold",
      label: "buy and hold",
      color: "var(--ink-faint)",
      points: timeline.frames
        .slice(0, frame + 1)
        .map((f) => ({ x: f.ts / 1e6, y: f.baseline ?? startingCash })),
    });
  }

  return (
    <div>
      <div style={{ display: "flex", alignItems: "center", gap: 10, marginBottom: 8, flexWrap: "wrap" }}>
        <button
          onClick={() => {
            if (frame >= total - 1) setFrame(0);
            setPlaying((p) => !p);
          }}
          style={{
            padding: "5px 14px",
            borderRadius: 6,
            border: "none",
            background: "var(--amber)",
            color: "var(--ground)",
            fontSize: 12.5,
            fontWeight: 600,
          }}
        >
          {playing ? "Pause" : frame >= total - 1 ? "Replay" : "Play"}
        </button>

        <input
          type="range"
          min={0}
          max={total - 1}
          value={frame}
          onChange={(e) => {
            setPlaying(false);
            setFrame(Number(e.target.value));
          }}
          aria-label="Scrub the run"
          style={{ flex: 1, minWidth: 120, accentColor: "var(--amber)" }}
        />

        <span className="mono" style={{ fontSize: 11, color: "var(--ink-faint)", whiteSpace: "nowrap" }}>
          {new Date(current.ts / 1e6).toLocaleDateString(undefined, {
            day: "numeric", month: "short", year: "2-digit",
          })}
        </span>

        <div style={{ display: "flex", gap: 2 }}>
          {SPEEDS.map((s) => (
            <button
              key={s}
              onClick={() => setSpeed(s)}
              style={{
                fontFamily: "var(--mono)",
                fontSize: 10.5,
                padding: "3px 6px",
                borderRadius: 4,
                color: speed === s ? "var(--ground)" : "var(--ink-faint)",
                background: speed === s ? "var(--amber)" : "transparent",
              }}
            >
              {s}×
            </button>
          ))}
        </div>
      </div>

      <Chart series={series} height={height} includeY={startingCash} fillFirst
        xFormat={(v) => new Date(v).toLocaleDateString(undefined, { month: "short", day: "numeric" })}
      />

      {/* What it owns right now, which is the question a universe makes worth
          asking: two good names held patiently and thirty churned through can
          produce the same return and are not the same strategy. */}
      <div style={{ display: "flex", gap: 18, flexWrap: "wrap", margin: "10px 0 0" }}>
        {agents.map((a, i) => {
          const { symbols, rotations } = selectionAt(current.fills[i] ?? []);
          const equity = current.equity[i]!;
          const move = (equity - startingCash) / startingCash;
          return (
            <div key={a.id} style={{ minWidth: 0, flex: "1 1 240px" }}>
              <div style={{ display: "flex", alignItems: "baseline", gap: 8 }}>
                <span style={{ fontSize: 12.5, color: a.color }}>{a.label}</span>
                <span className="num" style={{ fontSize: 13, color: "var(--ink)" }}>
                  {money(equity, 0)}
                </span>
                <span
                  className="num"
                  style={{ fontSize: 11.5, color: move >= 0 ? "var(--green)" : "var(--red)" }}
                >
                  {percent(move, 1, true)}
                </span>
              </div>
              <div style={{ fontSize: 11, color: "var(--ink-faint)", marginTop: 3 }}>
                {symbols.length === 0
                  ? "nothing yet"
                  : `${symbols.length} name${symbols.length === 1 ? "" : "s"} · ${rotations} trade${rotations === 1 ? "" : "s"}`}
              </div>
              {symbols.length > 0 && (
                <div
                  className="mono"
                  style={{
                    fontSize: 10.5,
                    color: "var(--ink-dim)",
                    marginTop: 3,
                    overflow: "hidden",
                    textOverflow: "ellipsis",
                    whiteSpace: "nowrap",
                  }}
                >
                  {symbols.slice(0, 8).join(" · ")}
                  {symbols.length > 8 ? ` +${symbols.length - 8}` : ""}
                </div>
              )}
            </div>
          );
        })}
      </div>

      <div style={{ marginTop: 12 }}>
        <div className="label" style={{ fontSize: 10, color: "var(--ink-label)", marginBottom: 5 }}>
          What it was thinking
        </div>
        <div style={{ maxHeight: 190, overflowY: "auto" }}>
          {/* Newest first, so the thing it just said is the thing you read. */}
          <ReasoningFeed events={[...(current.reasoning.flat() ?? [])].reverse()} />
        </div>
      </div>
    </div>
  );
}
