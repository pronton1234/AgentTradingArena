/**
 * Watching two agents fight.
 *
 * The duel is already over — the server computed it in seconds — so this is a
 * recording, and it says so. That framing matters: a viewer who thinks they are
 * watching live will read a pause as a stall, and someone who knows it is a
 * recording will reach for the scrubber.
 *
 * The layout is a split screen because the question being answered is
 * comparative. Two equity curves on one chart show who is winning; two
 * reasoning feeds side by side show why each of them thought it would.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Chart, type Series } from "../components/Chart";
import { ReasoningFeed } from "../components/ReasoningFeed";
import { api } from "../api/client";
import { money, percent, shortDate } from "../lib/format";
import { SPEEDS, type Speed, advance, buildTimeline, describeOutcome, frameInterval } from "../lib/replay";
import type { DuelReplay } from "../api/types";

/**
 * How many reasoning entries a side shows at once.
 *
 * The feed is cumulative, so by the last bar each agent has 250 of them. That
 * is unreadable and, worse, it is re-rendered on every frame of playback:
 * measured at day 290 it pinned the main thread at zero frames a second and
 * the scrubber advanced about one bar per second instead of twenty. Nobody
 * reads further back than the last few decisions during a replay, and the full
 * history is still there when paused.
 */
const FEED_LIMIT = 24;

const CHALLENGER = "var(--amber)";
const OPPONENT = "var(--blue)";
const BASELINE = "var(--ink-faint)";

export function Duel({ id, onBack }: { id: string; onBack: () => void }) {
  const [replay, setReplay] = useState<DuelReplay | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    const abort = new AbortController();
    api
      .duelReplay(id, abort.signal)
      .then(setReplay)
      .catch((e) => {
        if (abort.signal.aborted) return;
        setError(e instanceof Error ? e.message : String(e));
      });
    return () => abort.abort();
  }, [id]);

  if (error) {
    return <Centred>{error}</Centred>;
  }
  if (!replay) {
    return <Centred>Loading the recording…</Centred>;
  }
  return <Replay replay={replay} onBack={onBack} />;
}

function Replay({ replay, onBack }: { replay: DuelReplay; onBack: () => void }) {
  const timeline = useMemo(() => buildTimeline(replay), [replay]);
  const total = timeline.frames.length;

  const [cursor, setCursor] = useState(total > 0 ? total - 1 : 0);
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState<Speed>(2);
  // Buy-and-hold is off by default.
  //
  // It is useful context — both agents badly underperforming a rising market
  // is worth knowing — but it is not what this page is for, and it wrecks the
  // axis: in a duel over 2019 the benchmark tripled while both agents stayed
  // near their starting cash, squashing the entire head-to-head into a flat
  // band at the bottom of the chart. The number is in the header instead, and
  // this shows the line for anyone who wants it.
  const [showBaseline, setShowBaseline] = useState(false);

  // Start on the final frame, not the first: someone arriving from a challenge
  // wants the result, and pressing play to rewatch it is one click away.
  const frame = timeline.frames[Math.min(cursor, total - 1)];

  // Driven by requestAnimationFrame with an elapsed-time accumulator rather
  // than setInterval.
  //
  // Three reasons, in increasing order of how much they matter. It does not
  // drift, because each step is measured rather than assumed. It pauses
  // cleanly when the tab is hidden instead of being throttled to roughly one
  // frame a second, which is what a background setInterval becomes and which
  // reads as a bug. And it advances by however many bars the elapsed time is
  // worth, so 8× is genuinely eight times faster rather than eight times more
  // work per second than the browser will do.
  const frameRef = useRef<number | null>(null);
  useEffect(() => {
    if (!playing || total === 0) return;

    const perBar = frameInterval(speed);
    let previous = performance.now();
    let owed = 0;

    const step = (now: number) => {
      owed += now - previous;
      previous = now;

      const { bars, remainder } = advance(owed, perBar);
      if (bars > 0) {
        owed = remainder;
        setCursor((c) => {
          const next = c + bars;
          if (next >= total - 1) {
            setPlaying(false);
            return total - 1;
          }
          return next;
        });
      }
      frameRef.current = requestAnimationFrame(step);
    };

    frameRef.current = requestAnimationFrame(step);
    return () => {
      if (frameRef.current !== null) cancelAnimationFrame(frameRef.current);
    };
  }, [playing, speed, total]);

  const restart = useCallback(() => {
    setCursor(0);
    setPlaying(true);
  }, []);

  const challengerName = replay.challenger.result.agent_name;
  const opponentName = replay.opponent.result.agent_name;

  // Only the bars played so far, so the curves draw themselves as it runs.
  const shown = timeline.frames.slice(0, (frame?.index ?? 0) + 1);
  const series: Series[] = [
    {
      key: "challenger",
      label: challengerName,
      color: CHALLENGER,
      points: shown.map((f) => ({ x: f.ts, y: f.challengerEquity })),
      width: 2,
    },
    {
      key: "opponent",
      label: opponentName,
      color: OPPONENT,
      points: shown.map((f) => ({ x: f.ts, y: f.opponentEquity })),
      width: 2,
    },
  ];
  if (showBaseline) {
    series.push({
      key: "baseline",
      label: "buy and hold",
      color: BASELINE,
      points: shown.map((f) => ({ x: f.ts, y: f.baselineEquity })),
      width: 1,
    });
  }

  return (
    <div style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      <div style={{ maxWidth: 1280, margin: "0 auto", padding: "22px 26px 60px" }}>
        <button onClick={onBack} className="label" style={{ color: "var(--ink-faint)", marginBottom: 14 }}>
          ← back to the ladder
        </button>

        <Scoreboard
          replay={replay}
          challengerEquity={frame?.challengerEquity ?? replay.starting_cash}
          opponentEquity={frame?.opponentEquity ?? replay.starting_cash}
        />

        <section
          style={{
            border: "1px solid var(--rule)",
            borderRadius: 6,
            background: "var(--ground-raised)",
            marginTop: 18,
            overflow: "hidden",
          }}
        >
          <header
            style={{
              display: "flex",
              alignItems: "center",
              justifyContent: "space-between",
              gap: 12,
              padding: "9px 14px",
              borderBottom: "1px solid var(--rule-soft)",
              flexWrap: "wrap",
            }}
          >
            <span className="label" style={{ color: "var(--ink-label)" }}>
              Recording · {replay.symbols.join(", ")} · {replay.bars} days
            </span>
            <div style={{ display: "flex", alignItems: "center", gap: 14, flexWrap: "wrap" }}>
              <span style={{ fontSize: 11.5, color: "var(--ink-faint)" }}>
                {replay.interference
                  ? "Shared order book — they could fill each other"
                  : "Separate books — neither could touch the other"}
              </span>
              <button
                onClick={() => setShowBaseline((v) => !v)}
                style={{
                  fontSize: 11.5,
                  color: showBaseline ? "var(--amber)" : "var(--ink-faint)",
                  whiteSpace: "nowrap",
                }}
              >
                {showBaseline ? "hide" : "show"} buy and hold
              </button>
            </div>
          </header>

          <div style={{ padding: "8px 14px 4px" }}>
            <Chart
              series={series}
              height={300}
              includeY={replay.starting_cash}
              yFormat={(v) => money(v, 0)}
              xFormat={shortDate}
            />
          </div>

          <Transport
            cursor={frame?.index ?? 0}
            total={total}
            playing={playing}
            speed={speed}
            onSeek={(i) => {
              setPlaying(false);
              setCursor(i);
            }}
            onToggle={() => (frame?.index === total - 1 ? restart() : setPlaying((p) => !p))}
            onSpeed={setSpeed}
            atEnd={frame?.index === total - 1}
            dateOf={(i) => shortDate(timeline.timestamps[i] ?? 0)}
          />
        </section>

        <div
          style={{
            display: "grid",
            gridTemplateColumns: "repeat(auto-fit, minmax(min(320px, 100%), 1fr))",
            gap: 16,
            marginTop: 18,
          }}
        >
          <Side
            name={challengerName}
            colour={CHALLENGER}
            equity={frame?.challengerEquity ?? replay.starting_cash}
            starting={replay.starting_cash}
            fills={frame?.challengerFills.length ?? 0}
            reasoning={frame?.challengerReasoning ?? []}
            totalDecisions={frame?.challengerReasoning.length ?? 0}
            forfeited={replay.challenger.forfeited}
          />
          <Side
            name={opponentName}
            colour={OPPONENT}
            equity={frame?.opponentEquity ?? replay.starting_cash}
            starting={replay.starting_cash}
            fills={frame?.opponentFills.length ?? 0}
            reasoning={frame?.opponentReasoning ?? []}
            totalDecisions={frame?.opponentReasoning.length ?? 0}
            forfeited={replay.opponent.forfeited}
          />
        </div>
      </div>
    </div>
  );
}

function Scoreboard({
  replay,
  challengerEquity,
  opponentEquity,
}: {
  replay: DuelReplay;
  challengerEquity: number;
  opponentEquity: number;
}) {
  const challengerName = replay.challenger.result.agent_name;
  const opponentName = replay.opponent.result.agent_name;
  const leading = challengerEquity >= opponentEquity;

  return (
    <div>
      <h1 className="serif" style={{ fontSize: 30, margin: "0 0 6px", lineHeight: 1.15 }}>
        <span style={{ color: leading ? "var(--amber-bright)" : "var(--ink)" }}>{challengerName}</span>
        <span style={{ color: "var(--ink-faint)" }}> versus </span>
        <span style={{ color: leading ? "var(--ink)" : "var(--blue)" }}>{opponentName}</span>
      </h1>
      <p style={{ margin: 0, color: "var(--ink-dim)", fontSize: 13.5 }}>
        {describeOutcome(replay, challengerName, opponentName)}{" "}
        <span style={{ color: "var(--ink-faint)" }}>
          Buy and hold returned {percent(replay.baseline.metrics?.total_return ?? 0, 1, true)} over
          the same window.
        </span>{" "}
        {replay.agent_vs_agent_fills > 0 && (
          <span style={{ color: "var(--ink-faint)" }}>
            They traded with each other {replay.agent_vs_agent_fills} times.
          </span>
        )}
      </p>
    </div>
  );
}

function Transport({
  cursor,
  total,
  playing,
  speed,
  onSeek,
  onToggle,
  onSpeed,
  atEnd,
  dateOf,
}: {
  cursor: number;
  total: number;
  playing: boolean;
  speed: Speed;
  onSeek: (i: number) => void;
  onToggle: () => void;
  onSpeed: (s: Speed) => void;
  atEnd: boolean;
  dateOf: (i: number) => string;
}) {
  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 14,
        padding: "10px 14px 13px",
        borderTop: "1px solid var(--rule-soft)",
        flexWrap: "wrap",
      }}
    >
      <button
        onClick={onToggle}
        aria-label={playing ? "Pause" : atEnd ? "Watch again" : "Play"}
        style={{
          width: 34,
          height: 34,
          borderRadius: "50%",
          background: "var(--amber)",
          color: "var(--ground)",
          border: "none",
          display: "grid",
          placeItems: "center",
          fontSize: 13,
          flexShrink: 0,
        }}
      >
        {playing ? "❚❚" : atEnd ? "↺" : "▶"}
      </button>

      <input
        type="range"
        min={0}
        max={Math.max(0, total - 1)}
        value={cursor}
        onChange={(e) => onSeek(Number(e.target.value))}
        aria-label="Scrub through the duel"
        style={{ flex: "1 1 200px", minWidth: 0, accentColor: "var(--amber)" }}
      />

      <span className="num" style={{ fontSize: 11.5, color: "var(--ink-dim)", whiteSpace: "nowrap" }}>
        {dateOf(cursor)} · day {cursor + 1}/{total}
      </span>

      <div style={{ display: "flex", gap: 2 }}>
        {SPEEDS.map((s) => (
          <button
            key={s}
            onClick={() => onSpeed(s)}
            style={{
              fontSize: 11,
              padding: "3px 7px",
              borderRadius: 3,
              color: s === speed ? "var(--amber)" : "var(--ink-faint)",
              background: s === speed ? "var(--amber-wash)" : "transparent",
            }}
          >
            {s}×
          </button>
        ))}
      </div>
    </div>
  );
}

function Side({
  name,
  colour,
  equity,
  starting,
  fills,
  reasoning,
  totalDecisions,
  forfeited,
}: {
  name: string;
  colour: string;
  equity: number;
  starting: number;
  fills: number;
  reasoning: import("../api/types").ReasoningEvent[];
  totalDecisions: number;
  forfeited: boolean;
}) {
  // Newest first, and only the tail: see FEED_LIMIT.
  const recent = useMemo(
    () => reasoning.slice(-FEED_LIMIT).reverse(),
    [reasoning],
  );
  const change = starting > 0 ? equity / starting - 1 : 0;
  return (
    <section
      style={{
        border: "1px solid var(--rule)",
        borderTop: `2px solid ${colour}`,
        borderRadius: 6,
        background: "var(--ground-raised)",
        minWidth: 0,
        overflow: "hidden",
      }}
    >
      <header style={{ padding: "11px 14px", borderBottom: "1px solid var(--rule-soft)" }}>
        <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 10 }}>
          <span style={{ fontSize: 14, color: "var(--ink)" }}>{name}</span>
          <span className="num" style={{ fontSize: 15, color: change >= 0 ? "var(--green)" : "var(--red)" }}>
            {percent(change, 1, true)}
          </span>
        </div>
        <div style={{ display: "flex", gap: 12, marginTop: 4, fontSize: 11.5, color: "var(--ink-faint)" }}>
          <span className="num">{money(equity, 0)}</span>
          <span>{fills} trades</span>
          {forfeited && <span style={{ color: "var(--red)" }}>forfeited</span>}
        </div>
      </header>
      <div style={{ maxHeight: 340, overflow: "auto", padding: "0 14px" }}>
        <ReasoningFeed events={recent} />
        {totalDecisions > FEED_LIMIT && (
          <div style={{ padding: "8px 0 12px", fontSize: 11, color: "var(--ink-faint)" }}>
            showing the last {FEED_LIMIT} of {totalDecisions} decisions
          </div>
        )}
      </div>
    </section>
  );
}

function Centred({ children }: { children: React.ReactNode }) {
  return (
    <div style={{ flex: 1, display: "grid", placeItems: "center", color: "var(--ink-faint)", fontSize: 13 }}>
      {children}
    </div>
  );
}
