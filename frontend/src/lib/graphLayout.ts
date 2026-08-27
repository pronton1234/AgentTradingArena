/**
 * Layout for a LangGraph agent's shape.
 *
 * These graphs are small — a handful of nodes between __start__ and __end__ —
 * and they are almost always layered: observe, then decide, then branch. So a
 * longest-path ranking reads the way the author thinks about their agent, and
 * costs a few dozen lines instead of a layout library.
 */

import type { GraphEdge } from "../api/types";

export interface LaidOutNode {
  id: string;
  label: string;
  x: number;
  y: number;
  width: number;
  height: number;
  /** START and END are drawn as terminals rather than steps. */
  terminal: boolean;
}

export interface LaidOutEdge {
  source: string;
  target: string;
  conditional: boolean;
  /** An SVG path from the bottom of the source to the top of the target. */
  path: string;
  /** Midpoint, for a marker on conditional edges. */
  labelX: number;
  labelY: number;
}

export interface Layout {
  nodes: LaidOutNode[];
  edges: LaidOutEdge[];
  width: number;
  height: number;
}

const NODE_HEIGHT = 38;
const MIN_NODE_WIDTH = 96;
const CHAR_WIDTH = 7.4;
const H_GAP = 26;
const V_GAP = 46;
const PADDING = 18;

export function isTerminal(id: string): boolean {
  return id === "__start__" || id === "__end__";
}

/** "__start__" reads as START; everything else keeps the author's own name. */
export function nodeLabel(id: string): string {
  if (id === "__start__") return "START";
  if (id === "__end__") return "END";
  return id;
}

function nodeWidth(label: string): number {
  return Math.max(MIN_NODE_WIDTH, Math.round(label.length * CHAR_WIDTH) + 28);
}

/**
 * Rank each node by its longest path from the start.
 *
 * Longest path rather than shortest: if a node can be reached both directly and
 * through three intermediate steps, it belongs below all of them, or its edges
 * would point upward and the diagram would read backwards.
 */
function rankNodes(nodes: string[], edges: GraphEdge[]): Map<string, number> {
  const incoming = new Map<string, string[]>();
  const outgoing = new Map<string, string[]>();
  for (const id of nodes) {
    incoming.set(id, []);
    outgoing.set(id, []);
  }
  for (const e of edges) {
    if (!incoming.has(e.target) || !outgoing.has(e.source)) continue;
    if (e.source === e.target) continue; // a self-loop cannot define a rank
    incoming.get(e.target)!.push(e.source);
    outgoing.get(e.source)!.push(e.target);
  }

  const rank = new Map<string, number>();
  // Kahn's algorithm. Cycles are possible — an agent may loop back to reflect —
  // so anything still unranked at the end is placed after what it depends on.
  const pending = new Map<string, number>();
  const queue: string[] = [];
  for (const id of nodes) {
    const count = incoming.get(id)!.length;
    pending.set(id, count);
    if (count === 0) {
      rank.set(id, 0);
      queue.push(id);
    }
  }
  while (queue.length) {
    const id = queue.shift()!;
    for (const next of outgoing.get(id)!) {
      rank.set(next, Math.max(rank.get(next) ?? 0, (rank.get(id) ?? 0) + 1));
      pending.set(next, pending.get(next)! - 1);
      if (pending.get(next) === 0) queue.push(next);
    }
  }
  // Whatever a cycle left behind: seat it one below its deepest ranked parent.
  for (const id of nodes) {
    if (rank.has(id)) continue;
    const parents = incoming.get(id)!.map((p) => rank.get(p) ?? 0);
    rank.set(id, parents.length ? Math.max(...parents) + 1 : 0);
  }
  // END always sits at the bottom, even when a branch reaches it early.
  if (rank.has("__end__")) {
    const deepest = Math.max(...nodes.filter((n) => n !== "__end__").map((n) => rank.get(n) ?? 0), 0);
    rank.set("__end__", deepest + 1);
  }
  return rank;
}

export function layout(nodes: string[], edges: GraphEdge[]): Layout {
  if (nodes.length === 0) return { nodes: [], edges: [], width: 0, height: 0 };

  const rank = rankNodes(nodes, edges);
  const rows = new Map<number, string[]>();
  for (const id of nodes) {
    const r = rank.get(id) ?? 0;
    if (!rows.has(r)) rows.set(r, []);
    rows.get(r)!.push(id);
  }

  // Widest row decides the canvas; every other row is centred in it.
  let widest = 0;
  for (const row of rows.values()) {
    const w = row.reduce((sum, id) => sum + nodeWidth(nodeLabel(id)), 0) + H_GAP * (row.length - 1);
    widest = Math.max(widest, w);
  }
  const width = widest + PADDING * 2;

  const placed = new Map<string, LaidOutNode>();
  const ranks = [...rows.keys()].sort((a, b) => a - b);
  ranks.forEach((r, index) => {
    const row = rows.get(r)!;
    const rowWidth =
      row.reduce((sum, id) => sum + nodeWidth(nodeLabel(id)), 0) + H_GAP * (row.length - 1);
    let x = (width - rowWidth) / 2;
    const y = PADDING + index * (NODE_HEIGHT + V_GAP);
    for (const id of row) {
      const label = nodeLabel(id);
      const w = nodeWidth(label);
      placed.set(id, {
        id,
        label,
        x,
        y,
        width: w,
        height: NODE_HEIGHT,
        terminal: isTerminal(id),
      });
      x += w + H_GAP;
    }
  });

  const height = PADDING * 2 + ranks.length * NODE_HEIGHT + (ranks.length - 1) * V_GAP;

  const laidOutEdges: LaidOutEdge[] = [];
  for (const e of edges) {
    const from = placed.get(e.source);
    const to = placed.get(e.target);
    if (!from || !to) continue;

    const x1 = from.x + from.width / 2;
    const y1 = from.y + from.height;
    const x2 = to.x + to.width / 2;
    const y2 = to.y;

    let path: string;
    if (y2 <= y1) {
      // A loop back upward. Route it around the left so it does not cross the
      // nodes it is skipping.
      const side = Math.min(from.x, to.x) - 22;
      path =
        `M ${from.x} ${from.y + from.height / 2} ` +
        `C ${side} ${from.y + from.height / 2}, ${side} ${to.y + to.height / 2}, ` +
        `${to.x} ${to.y + to.height / 2}`;
    } else {
      const mid = (y1 + y2) / 2;
      path = `M ${x1} ${y1} C ${x1} ${mid}, ${x2} ${mid}, ${x2} ${y2}`;
    }

    laidOutEdges.push({
      source: e.source,
      target: e.target,
      conditional: e.conditional,
      path,
      labelX: (x1 + x2) / 2,
      labelY: (y1 + y2) / 2,
    });
  }

  return { nodes: [...placed.values()], edges: laidOutEdges, width, height };
}
