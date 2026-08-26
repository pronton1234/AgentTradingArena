/**
 * Plays the recorded demo reel on a loop.
 *
 * The landing page has to show the product working within a second of arriving,
 * with no backend and no waiting. A real recording replayed client-side does
 * that — and because every value in it came out of an actual run, the page is
 * showing the truth rather than a mock-up. It is labelled a recording; a
 * visitor should never be misled into thinking it is live.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import reel from "./reel.json";

export interface ReelAgent {
  name: string;
  strategy: string;
  equity: number[];
  final_return: number;
  max_drawdown: number;
  trades: number;
  agent_vs_agent: number;
  halted: boolean;
  reasoning: {
    ts: number;
    thesis: string;
    explanation: string;
    actions: string[];
    rejections: string[];
    used_llm: boolean;
    model: string | null;
  }[];
  fills: { ts: number; side: string; price: number; qty: number; symbol: string; vs_agent: boolean }[];
}

export interface Reel {
  recorded: boolean;
  symbols: string[];
  bars: number;
  starting_cash: number;
  timeline: number[];
  agents: ReelAgent[];
  baseline: { name: string; equity: number[]; final_return: number };
}

export const REEL = reel as unknown as Reel;

/** Milliseconds per frame. 90 frames at 130ms is a ~12 second loop. */
const FRAME_MS = 130;
/** Frames held at the end so the final standings are readable before it loops. */
const HOLD_FRAMES = 14;

/** Whether the viewer has asked for less motion. */
function prefersReducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

export function useReel(paused = false) {
  const reduced = prefersReducedMotion();
  // Someone who has asked for less motion gets the finished run rather than a
  // looping animation. They still see every number and the whole feed — the
  // page loses nothing but the movement, which is exactly what was asked for.
  const [frame, setFrame] = useState(() => (reduced ? REEL.timeline.length - 1 : 0));
  const raf = useRef<number | null>(null);
  const started = useRef<number>(0);

  useEffect(() => {
    if (paused || reduced) return;
    const total = REEL.timeline.length + HOLD_FRAMES;
    started.current = performance.now();

    const tick = (now: number) => {
      const elapsed = now - started.current;
      const next = Math.floor(elapsed / FRAME_MS) % total;
      setFrame(Math.min(next, REEL.timeline.length - 1));
      raf.current = requestAnimationFrame(tick);
    };
    raf.current = requestAnimationFrame(tick);
    return () => {
      if (raf.current !== null) cancelAnimationFrame(raf.current);
    };
  }, [paused, reduced]);

  const upTo = frame + 1;

  /** Each agent's equity so far, plus the reasoning it has produced by now. */
  const state = useMemo(() => {
    const ts = REEL.timeline[frame] ?? 0;
    return {
      ts,
      frame,
      progress: upTo / REEL.timeline.length,
      agents: REEL.agents.map((agent) => ({
        ...agent,
        equitySoFar: agent.equity.slice(0, upTo),
        current: agent.equity[frame] ?? REEL.starting_cash,
        // Only what has "happened" by this frame, so the feed fills in as the
        // reel plays rather than appearing complete from the first moment.
        reasoningSoFar: agent.reasoning.filter((r) => r.ts <= ts),
      })),
      baseline: {
        ...REEL.baseline,
        equitySoFar: REEL.baseline.equity.slice(0, upTo),
        current: REEL.baseline.equity[frame] ?? REEL.starting_cash,
      },
    };
  }, [frame, upTo]);

  /** The newest reasoning across all agents, most recent first. */
  const feed = useMemo(() => {
    const ts = state.ts;
    return REEL.agents
      .flatMap((a) => a.reasoning.map((r) => ({ ...r, agent: a.name, strategy: a.strategy })))
      .filter((r) => r.ts <= ts)
      .sort((a, b) => b.ts - a.ts)
      .slice(0, 6);
  }, [state.ts]);

  return { ...state, feed };
}
