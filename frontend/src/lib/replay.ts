/**
 * Turning a finished duel into something that can be scrubbed.
 *
 * The whole recording is already in memory — both equity curves, every fill,
 * every line of reasoning — so a frame is a lookup rather than a computation.
 * That is what makes the scrubber able to move backwards as cheaply as
 * forwards, which a streamed replay cannot do.
 *
 * The work here is aligning the two sides. Each agent's equity curve has a
 * point per bar, but their fills and reasoning arrive at whatever moments they
 * acted, so "what did both agents look like at bar 90" needs an index built
 * once rather than a filter run per frame.
 */

import type { AgentResult, DuelReplay, Fill, ReasoningEvent } from "../api/types";

export interface Frame {
  index: number;
  ts: number;
  challengerEquity: number;
  opponentEquity: number;
  baselineEquity: number;
  /** Everything each side had said or done up to and including this bar. */
  challengerReasoning: ReasoningEvent[];
  opponentReasoning: ReasoningEvent[];
  challengerFills: Fill[];
  opponentFills: Fill[];
}

export interface Timeline {
  /** One entry per bar of the duel. */
  timestamps: number[];
  frames: Frame[];
  /** Who was ahead at each bar, for the lead-change markers. */
  leader: ("challenger" | "opponent" | "tied")[];
  /** Bars where the lead changed hands, which is the interesting part. */
  leadChanges: number[];
}

/**
 * Build the timeline once, when the replay loads.
 *
 * Everything is bucketed by bar in a single pass. Doing it per frame would be
 * O(bars × events) and would make the scrubber stutter on a duel with a chatty
 * agent.
 */
export function buildTimeline(replay: DuelReplay): Timeline {
  const timestamps = replay.challenger.result.equity_curve.map((p) => p.ts);
  if (timestamps.length === 0) {
    return { timestamps: [], frames: [], leader: [], leadChanges: [] };
  }

  const challengerReasoning = bucket(timestamps, replay.challenger.result.reasoning, (e) => e.ts);
  const opponentReasoning = bucket(timestamps, replay.opponent.result.reasoning, (e) => e.ts);
  const challengerFills = bucket(timestamps, replay.challenger.result.fills, (f) => f.ts);
  const opponentFills = bucket(timestamps, replay.opponent.result.fills, (f) => f.ts);

  const opponentEquity = alignTo(timestamps, replay.opponent.result);
  const baselineEquity = alignTo(timestamps, replay.baseline);

  const frames: Frame[] = [];
  const leader: Timeline["leader"] = [];
  const leadChanges: number[] = [];

  // Accumulated rather than sliced per frame: the feed shows everything said so
  // far, and rebuilding that from scratch each frame is the same O(n²).
  const cReasoning: ReasoningEvent[] = [];
  const oReasoning: ReasoningEvent[] = [];
  const cFills: Fill[] = [];
  const oFills: Fill[] = [];

  timestamps.forEach((ts, i) => {
    cReasoning.push(...(challengerReasoning[i] ?? []));
    oReasoning.push(...(opponentReasoning[i] ?? []));
    cFills.push(...(challengerFills[i] ?? []));
    oFills.push(...(opponentFills[i] ?? []));

    const challengerEq = replay.challenger.result.equity_curve[i]?.equity ?? 0;
    const opponentEq = opponentEquity[i] ?? 0;

    frames.push({
      index: i,
      ts,
      challengerEquity: challengerEq,
      opponentEquity: opponentEq,
      baselineEquity: baselineEquity[i] ?? 0,
      // Copies, so a frame handed to React is not mutated by the next bar.
      challengerReasoning: [...cReasoning],
      opponentReasoning: [...oReasoning],
      challengerFills: [...cFills],
      opponentFills: [...oFills],
    });

    const who = challengerEq > opponentEq ? "challenger" : challengerEq < opponentEq ? "opponent" : "tied";
    leader.push(who);
    // A lead change is only interesting once someone was actually ahead: the
    // opening bars are tied by construction, and counting the first move off
    // that as a change would report one on every duel.
    const previous = leader[i - 1];
    if (i > 0 && previous !== "tied" && who !== "tied" && who !== previous) {
      leadChanges.push(i);
    }
  });

  return { timestamps, frames, leader, leadChanges };
}

/** Group events into per-bar buckets in one pass. */
function bucket<T>(timestamps: number[], items: T[], at: (item: T) => number): T[][] {
  const buckets: T[][] = timestamps.map(() => []);
  if (items.length === 0) return buckets;

  // Both are in time order, so a single moving cursor is enough.
  let cursor = 0;
  for (const item of items) {
    const ts = at(item);
    while (cursor < timestamps.length - 1 && timestamps[cursor + 1]! <= ts) cursor++;
    buckets[cursor]!.push(item);
  }
  return buckets;
}

/**
 * Read one agent's equity onto the other's timeline.
 *
 * With interference off the two ran in separate engines, so their curves are
 * the same length by construction. This exists for the case where they are not
 * — a forfeited agent stops producing points — and carries the last known value
 * forward rather than dropping to zero, which would draw a cliff that never
 * happened.
 */
function alignTo(timestamps: number[], agent: AgentResult): number[] {
  const out: number[] = [];
  let cursor = 0;
  let last = agent.equity_curve[0]?.equity ?? agent.starting_cash;

  for (const ts of timestamps) {
    while (cursor < agent.equity_curve.length && agent.equity_curve[cursor]!.ts <= ts) {
      last = agent.equity_curve[cursor]!.equity;
      cursor++;
    }
    out.push(last);
  }
  return out;
}

/** Playback speeds offered by the scrubber. */
export const SPEEDS = [0.5, 1, 2, 4, 8] as const;
export type Speed = (typeof SPEEDS)[number];

/** Milliseconds between bars at 1×. */
export const BASE_FRAME_MS = 90;

export function frameInterval(speed: Speed): number {
  return BASE_FRAME_MS / speed;
}

/**
 * How many bars a stretch of elapsed time is worth.
 *
 * Playback measures real time rather than counting ticks, so it cannot drift,
 * and a frame that arrives late advances by however many bars it owes instead
 * of falling behind. The remainder is carried into the next frame — dropping it
 * would lose a fraction of a bar every frame, which at 8× is most of a bar a
 * second.
 */
export function advance(owedMs: number, perBarMs: number): { bars: number; remainder: number } {
  if (perBarMs <= 0 || owedMs < 0) return { bars: 0, remainder: 0 };
  const bars = Math.floor(owedMs / perBarMs);
  return { bars, remainder: owedMs - bars * perBarMs };
}

/** A duel's headline, in words rather than numbers. */
export function describeOutcome(replay: DuelReplay, challengerName: string, opponentName: string): string {
  if (replay.challenger.forfeited && replay.opponent.forfeited) {
    return "Both agents stopped answering.";
  }
  if (replay.challenger.forfeited) return `${challengerName} stopped answering and forfeited.`;
  if (replay.opponent.forfeited) return `${opponentName} stopped answering and forfeited.`;

  const margin = Math.abs(replay.margin * 100);
  if (replay.outcome === "draw") return "Too close to call.";
  const winner = replay.outcome === "challenger_wins" ? challengerName : opponentName;
  return `${winner} won by ${margin.toFixed(1)} percentage points.`;
}
