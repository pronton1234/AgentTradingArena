import { describe, expect, it } from "vitest";
import {
  advance,
  buildRunTimeline,
  buildTimeline,
  describeOutcome,
  frameInterval,
  selectionAt,
} from "./replay";
import type { AgentResult, DuelReplay, DuelSide, Fill } from "../api/types";

const DAY = 86_400_000_000_000;

function agent(equities: number[], overrides: Partial<AgentResult> = {}): AgentResult {
  return {
    agent_id: 1,
    agent_name: "a",
    strategy: "s",
    starting_cash: 100,
    final_equity: equities[equities.length - 1] ?? 100,
    metrics: {} as never,
    equity_curve: equities.map((equity, i) => ({
      ts: i * DAY,
      equity,
      cash: 0,
      gross_exposure: 0,
      drawdown: 0,
    })),
    fills: [],
    round_trips: [],
    reasoning: [],
    rejection_counts: [],
    agent_vs_agent_fills: 0,
    llm_calls: 0,
    ...overrides,
  };
}

const side = (result: AgentResult, forfeited = false): DuelSide => ({
  result,
  forfeited,
  failed_decisions: forfeited ? 3 : 0,
});

function replay(
  challenger: AgentResult,
  opponent: AgentResult,
  overrides: Partial<DuelReplay> = {},
): DuelReplay {
  return {
    duel_id: "d",
    seed: 1,
    symbols: ["BTC-USD"],
    interval: "1d",
    from_ts: 0,
    to_ts: 0,
    bars: challenger.equity_curve.length,
    starting_cash: 100,
    interference: true,
    challenger: side(challenger),
    opponent: side(opponent),
    baseline: agent(challenger.equity_curve.map(() => 100)),
    outcome: "draw",
    margin: 0,
    agent_vs_agent_fills: 0,
    elapsed_ms: 1,
    ...overrides,
  };
}

describe("building a replay timeline", () => {
  it("produces one frame per bar", () => {
    const t = buildTimeline(replay(agent([100, 110, 120]), agent([100, 90, 80])));
    expect(t.frames).toHaveLength(3);
    expect(t.timestamps).toEqual([0, DAY, 2 * DAY]);
  });

  it("carries both sides' equity on the same timeline", () => {
    const t = buildTimeline(replay(agent([100, 110, 120]), agent([100, 90, 80])));
    expect(t.frames[2]!.challengerEquity).toBe(120);
    expect(t.frames[2]!.opponentEquity).toBe(80);
  });

  it("accumulates reasoning rather than showing only the current bar", () => {
    // The feed shows everything said so far — that is what makes it readable
    // when you scrub to the middle of a duel.
    const chatty = agent([100, 110, 120], {
      reasoning: [0, DAY, 2 * DAY].map((ts, i) => ({
        ts,
        tick: i,
        agent_id: 1,
        agent_name: "a",
        thesis: `bar ${i}`,
        explanation: "",
        confidence: 0,
        signals: {},
        decided_by: "x",
        used_llm: false,
        model: "",
        latency_ms: 0,
        actions: [],
        rejections: [],
      })),
    });
    const t = buildTimeline(replay(chatty, agent([100, 100, 100])));
    expect(t.frames[0]!.challengerReasoning).toHaveLength(1);
    expect(t.frames[2]!.challengerReasoning).toHaveLength(3);
    expect(t.frames[2]!.challengerReasoning[2]!.thesis).toBe("bar 2");
  });

  it("does not let one frame mutate another", () => {
    // A frame handed to React must not change when the next bar is built.
    const chatty = agent([100, 110], {
      reasoning: [
        {
          ts: DAY,
          tick: 1,
          agent_id: 1,
          agent_name: "a",
          thesis: "late",
          explanation: "",
          confidence: 0,
          signals: {},
          decided_by: "x",
          used_llm: false,
          model: "",
          latency_ms: 0,
          actions: [],
          rejections: [],
        },
      ],
    });
    const t = buildTimeline(replay(chatty, agent([100, 100])));
    expect(t.frames[0]!.challengerReasoning).toHaveLength(0);
    expect(t.frames[1]!.challengerReasoning).toHaveLength(1);
  });

  it("tracks who is ahead", () => {
    const t = buildTimeline(replay(agent([100, 110, 90]), agent([100, 100, 100])));
    expect(t.leader).toEqual(["tied", "challenger", "opponent"]);
  });

  it("reports a lead change only once someone was actually ahead", () => {
    // Every duel opens tied. Counting the first move off that as a change would
    // report one on every duel ever fought.
    const t = buildTimeline(replay(agent([100, 110, 120]), agent([100, 100, 100])));
    expect(t.leadChanges).toEqual([]);
  });

  it("finds a real lead change", () => {
    const t = buildTimeline(replay(agent([100, 120, 80]), agent([100, 100, 100])));
    expect(t.leadChanges).toEqual([2]);
  });

  it("carries a forfeited agent's last equity forward rather than to zero", () => {
    // Dropping to zero would draw a cliff that never happened.
    const quitter = agent([100, 105]); // stopped producing points at bar 2
    const t = buildTimeline(replay(agent([100, 110, 120, 130]), quitter));
    expect(t.frames).toHaveLength(4);
    expect(t.frames[3]!.opponentEquity).toBe(105);
  });

  it("handles a duel with no bars at all", () => {
    const t = buildTimeline(replay(agent([]), agent([])));
    expect(t.frames).toEqual([]);
    expect(t.timestamps).toEqual([]);
  });

  it("buckets fills onto the right bars", () => {
    const trader = agent([100, 110, 120], {
      fills: [
        { ts: DAY, symbol: "BTC-USD", side: "buy", qty: 1, price: 10, fee: 0, vs_agent: false } as never,
        { ts: 2 * DAY, symbol: "BTC-USD", side: "sell", qty: 1, price: 12, fee: 0, vs_agent: false } as never,
      ],
    });
    const t = buildTimeline(replay(trader, agent([100, 100, 100])));
    expect(t.frames[0]!.challengerFills).toHaveLength(0);
    expect(t.frames[1]!.challengerFills).toHaveLength(1);
    expect(t.frames[2]!.challengerFills).toHaveLength(2);
  });
});

describe("describing an outcome", () => {
  it("names the winner and the margin", () => {
    const r = replay(agent([100, 130]), agent([100, 110]), {
      outcome: "challenger_wins",
      margin: 0.2,
    });
    expect(describeOutcome(r, "mine", "theirs")).toBe("mine won by 20.0 percentage points.");
  });

  it("says when a duel was too close", () => {
    const r = replay(agent([100]), agent([100]), { outcome: "draw", margin: 0 });
    expect(describeOutcome(r, "mine", "theirs")).toBe("Too close to call.");
  });

  it("says plainly when someone stopped answering", () => {
    // A forfeit is a different thing from losing, and the replay should say so.
    const r = replay(agent([100, 130]), agent([100, 110]), {
      outcome: "opponent_wins",
      margin: 0.2,
      challenger: side(agent([100, 130]), true),
    });
    expect(describeOutcome(r, "mine", "theirs")).toContain("stopped answering");
  });
});

describe("playback speed", () => {
  it("runs faster at higher multipliers", () => {
    expect(frameInterval(2)).toBeLessThan(frameInterval(1));
    expect(frameInterval(0.5)).toBeGreaterThan(frameInterval(1));
  });
});

describe("advancing playback by elapsed time", () => {
  it("advances one bar per interval", () => {
    expect(advance(90, 90)).toEqual({ bars: 1, remainder: 0 });
  });

  it("carries the remainder rather than dropping it", () => {
    // Dropping it loses a fraction of a bar every frame, which at 8× is most
    // of a bar a second.
    expect(advance(100, 90)).toEqual({ bars: 1, remainder: 10 });
  });

  it("catches up after a late frame instead of falling behind", () => {
    // A tab that was busy for 500ms owes five bars at 90ms, not one.
    expect(advance(500, 90).bars).toBe(5);
  });

  it("does not advance before a full bar has elapsed", () => {
    expect(advance(40, 90)).toEqual({ bars: 0, remainder: 40 });
  });

  it("does not drift over many frames", () => {
    // The property the accumulator exists for: 100 frames of 33ms is 3300ms,
    // which is exactly 36 bars at 90ms with 60ms left over.
    let owed = 0;
    let bars = 0;
    for (let i = 0; i < 100; i++) {
      owed += 33;
      const step = advance(owed, 90);
      bars += step.bars;
      owed = step.remainder;
    }
    expect(bars).toBe(Math.floor(3300 / 90));
  });

  it("is safe with nonsense input", () => {
    expect(advance(-5, 90)).toEqual({ bars: 0, remainder: 0 });
    expect(advance(100, 0)).toEqual({ bars: 0, remainder: 0 });
  });
});

// --- the general timeline ---------------------------------------------------

function agentResult(
  overrides: Partial<AgentResult> & { equity: [number, number][] },
): AgentResult {
  return {
    agent_id: 1,
    agent_name: "test",
    starting_cash: 100_000,
    final_equity: overrides.equity.at(-1)?.[1] ?? 100_000,
    equity_curve: overrides.equity.map(([ts, equity]) => ({
      ts,
      equity,
      cash: equity,
      gross_exposure: 0,
      drawdown: 0,
    })),
    fills: [],
    reasoning: [],
    round_trips: [],
    agent_vs_agent_fills: 0,
    llm_calls: 0,
    rejection_counts: {},
    metrics: {} as AgentResult["metrics"],
    ...overrides,
  } as AgentResult;
}

describe("buildRunTimeline", () => {
  it("carries one frame per bar for every agent", () => {
    const a = agentResult({ equity: [[1, 100], [2, 110], [3, 120]] });
    const b = agentResult({ equity: [[1, 100], [2, 90], [3, 95]], agent_id: 2 });

    const t = buildRunTimeline([
      { id: 1, label: "A", color: "red", result: a },
      { id: 2, label: "B", color: "blue", result: b },
    ]);

    expect(t.frames).toHaveLength(3);
    expect(t.frames[2]!.equity).toEqual([120, 95]);
  });

  // An agent that halted early holds its last equity rather than vanishing,
  // because that is what actually happened to it.
  it("uses the longest curve as the clock", () => {
    const long = agentResult({ equity: [[1, 100], [2, 101], [3, 102], [4, 103]] });
    const short = agentResult({ equity: [[1, 100], [2, 90]], agent_id: 2 });

    const t = buildRunTimeline([
      { id: 1, label: "A", color: "red", result: long },
      { id: 2, label: "B", color: "blue", result: short },
    ]);

    expect(t.frames).toHaveLength(4);
    expect(t.frames[3]!.equity[1]).toBe(90);
  });

  // At bar 90 you want everything said so far, not only what was said on bar 90.
  it("accumulates reasoning rather than replacing it", () => {
    const withTalk = agentResult({
      equity: [[10, 100], [20, 101], [30, 102]],
      reasoning: [
        { ts: 10, agent_id: 1, agent_name: "a", tick: 1, thesis: "first", explanation: "", confidence: 0.5 },
        { ts: 30, agent_id: 1, agent_name: "a", tick: 3, thesis: "second", explanation: "", confidence: 0.5 },
      ] as AgentResult["reasoning"],
    });

    const t = buildRunTimeline([{ id: 1, label: "A", color: "red", result: withTalk }]);
    expect(t.frames[0]!.reasoning[0]).toHaveLength(1);
    expect(t.frames[1]!.reasoning[0]).toHaveLength(1);
    expect(t.frames[2]!.reasoning[0]).toHaveLength(2);
  });

  it("survives a run with no bars", () => {
    const empty = agentResult({ equity: [] });
    const t = buildRunTimeline([{ id: 1, label: "A", color: "red", result: empty }]);
    expect(t.frames).toEqual([]);
    expect(t.timestamps).toEqual([]);
  });

  it("carries the baseline when one is given", () => {
    const a = agentResult({ equity: [[1, 100], [2, 110]] });
    const hold = agentResult({ equity: [[1, 100], [2, 105]], agent_id: 99 });

    const t = buildRunTimeline([{ id: 1, label: "A", color: "red", result: a }], hold);
    expect(t.frames[1]!.baseline).toBe(105);
  });
});

describe("selectionAt", () => {
  // "It returned 40%" says nothing about whether it found two good names and
  // sat still or churned through thirty.
  it("reports what was held, in the order first bought", () => {
    const fills = [
      { symbol: "AAPL" },
      { symbol: "MSFT" },
      { symbol: "AAPL" },
      { symbol: "NVDA" },
    ] as Fill[];

    const { symbols, rotations } = selectionAt(fills);
    expect(symbols).toEqual(["AAPL", "MSFT", "NVDA"]);
    expect(rotations).toBe(4);
  });

  it("is empty before anything is bought", () => {
    expect(selectionAt([])).toEqual({ symbols: [], rotations: 0 });
  });
});
