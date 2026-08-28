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

// --- any run, any number of agents ------------------------------------------

/**
 * One agent in a replay.
 *
 * The duel timeline above is the two-agent case with the sides named. This is
 * the general one: a backtest has one agent or five, and the builder's preview
 * has whichever is being written right now.
 */
export interface RunAgent {
  id: number;
  label: string;
  color: string;
  result: AgentResult;
}

/** What was true at one bar, for every agent at once. */
export interface RunFrame {
  index: number;
  ts: number;
  /** Equity per agent, in the order they were given. */
  equity: number[];
  /** Buy-and-hold at this bar, when a baseline was supplied. */
  baseline?: number;
  /** Everything each agent had said up to and including this bar. */
  reasoning: ReasoningEvent[][];
  fills: Fill[][];
}

export interface RunTimeline {
  timestamps: number[];
  frames: RunFrame[];
}

/**
 * Build a scrubbable timeline from a finished run.
 *
 * Same trade as the duel version: everything is already in memory, so a frame
 * is a lookup rather than a computation, and scrubbing backwards costs exactly
 * what scrubbing forwards does. Building the index once is what keeps a
 * thousand-bar replay from re-filtering every fill on every frame.
 */
export function buildRunTimeline(agents: RunAgent[], baseline?: AgentResult): RunTimeline {
  // The longest curve defines the clock. Agents that halted early simply hold
  // their last equity, which is what actually happened to them.
  const timestamps =
    agents
      .map((a) => a.result.equity_curve.map((p) => p.ts))
      .reduce<number[]>((longest, curve) => (curve.length > longest.length ? curve : longest), []) ??
    [];

  if (timestamps.length === 0) {
    return { timestamps: [], frames: [] };
  }

  const equity = agents.map((a) => alignTo(timestamps, a.result));
  const reasoning = agents.map((a) => bucket(timestamps, a.result.reasoning, (e) => e.ts));
  const fills = agents.map((a) => bucket(timestamps, a.result.fills, (f) => f.ts));
  const baselineEquity = baseline ? alignTo(timestamps, baseline) : undefined;

  // Reasoning and fills accumulate: at bar 90 you want everything said so far,
  // not only what was said on bar 90. Built cumulatively here rather than
  // sliced per frame, which would be quadratic over a long run.
  const seenReasoning = agents.map<ReasoningEvent[]>(() => []);
  const seenFills = agents.map<Fill[]>(() => []);

  const frames: RunFrame[] = timestamps.map((ts, i) => {
    agents.forEach((_, a) => {
      seenReasoning[a] = seenReasoning[a]!.concat(reasoning[a]![i] ?? []);
      seenFills[a] = seenFills[a]!.concat(fills[a]![i] ?? []);
    });
    return {
      index: i,
      ts,
      equity: agents.map((_, a) => equity[a]![i] ?? a),
      baseline: baselineEquity?.[i],
      reasoning: seenReasoning.map((r) => r.slice()),
      fills: seenFills.map((f) => f.slice()),
    };
  });

  return { timestamps, frames };
}

/**
 * Which symbols an agent held by a given frame, and how often it changed its
 * mind.
 *
 * The question a universe makes worth asking. "It returned 40%" says nothing
 * about whether it found two good names and sat still or churned through
 * thirty; those are different strategies with the same number.
 */
export function selectionAt(fills: Fill[]): { symbols: string[]; rotations: number } {
  const order: string[] = [];
  const seen = new Set<string>();
  for (const f of fills) {
    if (!seen.has(f.symbol)) {
      seen.add(f.symbol);
      order.push(f.symbol);
    }
  }
  return { symbols: order, rotations: fills.length };
}
