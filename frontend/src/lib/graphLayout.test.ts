import { describe, expect, it } from "vitest";
import { layout, nodeLabel } from "./graphLayout";
import type { GraphEdge } from "../api/types";

const edge = (source: string, target: string, conditional = false): GraphEdge => ({
  source,
  target,
  conditional,
});

const rowOf = (l: ReturnType<typeof layout>, id: string) => l.nodes.find((n) => n.id === id)!.y;

describe("graph layout", () => {
  it("reads downward from start to end", () => {
    const l = layout(
      ["__start__", "observe", "act", "__end__"],
      [edge("__start__", "observe"), edge("observe", "act"), edge("act", "__end__")],
    );
    expect(rowOf(l, "__start__")).toBeLessThan(rowOf(l, "observe"));
    expect(rowOf(l, "observe")).toBeLessThan(rowOf(l, "act"));
    expect(rowOf(l, "act")).toBeLessThan(rowOf(l, "__end__"));
  });

  it("puts the branches of a conditional edge side by side", () => {
    const l = layout(
      ["__start__", "decide", "buy", "sell", "__end__"],
      [
        edge("__start__", "decide"),
        edge("decide", "buy", true),
        edge("decide", "sell", true),
        edge("buy", "__end__"),
        edge("sell", "__end__"),
      ],
    );
    const buy = l.nodes.find((n) => n.id === "buy")!;
    const sell = l.nodes.find((n) => n.id === "sell")!;
    expect(buy.y).toBe(sell.y);
    expect(buy.x).not.toBe(sell.x);
    // And they must not overlap.
    const [left, right] = buy.x < sell.x ? [buy, sell] : [sell, buy];
    expect(left.x + left.width).toBeLessThanOrEqual(right.x);
  });

  it("keeps END below everything, even when a branch reaches it early", () => {
    // A short-circuit path to END must not drag END up beside the long path.
    const l = layout(
      ["__start__", "check", "quit", "work", "more", "__end__"],
      [
        edge("__start__", "check"),
        edge("check", "quit", true),
        edge("check", "work", true),
        edge("quit", "__end__"),
        edge("work", "more"),
        edge("more", "__end__"),
      ],
    );
    const end = rowOf(l, "__end__");
    for (const n of l.nodes) {
      if (n.id !== "__end__") expect(n.y).toBeLessThan(end);
    }
  });

  it("ranks by the longest path, so no edge points upward", () => {
    // `late` is reachable directly from start and via two hops; it belongs
    // below both, or the diagram reads backwards.
    const l = layout(
      ["__start__", "a", "b", "late", "__end__"],
      [
        edge("__start__", "a"),
        edge("__start__", "late"),
        edge("a", "b"),
        edge("b", "late"),
        edge("late", "__end__"),
      ],
    );
    expect(rowOf(l, "late")).toBeGreaterThan(rowOf(l, "b"));
  });

  it("survives a cycle rather than looping forever", () => {
    const l = layout(
      ["__start__", "think", "reflect", "__end__"],
      [
        edge("__start__", "think"),
        edge("think", "reflect"),
        edge("reflect", "think", true),
        edge("think", "__end__", true),
      ],
    );
    expect(l.nodes).toHaveLength(4);
    expect(l.edges).toHaveLength(4);
    for (const n of l.nodes) {
      expect(Number.isFinite(n.x)).toBe(true);
      expect(Number.isFinite(n.y)).toBe(true);
    }
  });

  it("gives every edge a drawable path", () => {
    const l = layout(
      ["__start__", "a", "__end__"],
      [edge("__start__", "a"), edge("a", "__end__")],
    );
    for (const e of l.edges) {
      expect(e.path.startsWith("M ")).toBe(true);
      expect(e.path).not.toContain("NaN");
    }
  });

  it("drops edges that name a node the graph does not have", () => {
    // A malformed response should thin the diagram, not crash the page.
    const l = layout(["__start__", "a"], [edge("__start__", "a"), edge("a", "ghost")]);
    expect(l.edges).toHaveLength(1);
  });

  it("handles an empty graph", () => {
    const l = layout([], []);
    expect(l.nodes).toHaveLength(0);
    expect(l.width).toBe(0);
  });

  it("widens a node to fit a long name", () => {
    const l = layout(["__start__", "a_very_long_node_name_indeed"], []);
    const long = l.nodes.find((n) => n.id === "a_very_long_node_name_indeed")!;
    const short = l.nodes.find((n) => n.id === "__start__")!;
    expect(long.width).toBeGreaterThan(short.width);
  });

  it("names the terminals in plain language", () => {
    expect(nodeLabel("__start__")).toBe("START");
    expect(nodeLabel("__end__")).toBe("END");
    expect(nodeLabel("measure_regime")).toBe("measure_regime");
  });

  it("marks the terminals so they can be drawn differently", () => {
    const l = layout(["__start__", "work", "__end__"], []);
    expect(l.nodes.find((n) => n.id === "__start__")!.terminal).toBe(true);
    expect(l.nodes.find((n) => n.id === "work")!.terminal).toBe(false);
  });

  it("centres every row in the widest one", () => {
    const l = layout(
      ["__start__", "a", "b", "c"],
      [edge("__start__", "a"), edge("__start__", "b"), edge("__start__", "c")],
    );
    const start = l.nodes.find((n) => n.id === "__start__")!;
    const centre = start.x + start.width / 2;
    expect(Math.abs(centre - l.width / 2)).toBeLessThan(1);
  });
});
