/**
 * An agent's graph, drawn from what LangGraph reports about it.
 *
 * This is the thing that makes "the agent is the shape you described" visible.
 * A user reads their own node names back — observe, decide, buy, stand_aside —
 * and can see the branch they asked for as an actual fork.
 */

import { useMemo } from "react";
import type { GraphEdge } from "../api/types";
import { layout } from "../lib/graphLayout";

export function GraphView({
  nodes,
  edges,
  active,
  empty = "The diagram appears once the code runs.",
}: {
  nodes: string[];
  edges: GraphEdge[];
  /** Highlight one node, for stepping through a decision. */
  active?: string;
  empty?: string;
}) {
  const shape = useMemo(() => layout(nodes, edges), [nodes, edges]);

  if (shape.nodes.length === 0) {
    return (
      <div
        style={{
          display: "grid",
          placeItems: "center",
          minHeight: 180,
          color: "var(--ink-faint)",
          fontSize: 12.5,
          textAlign: "center",
          padding: 20,
        }}
      >
        {empty}
      </div>
    );
  }

  return (
    <div style={{ overflow: "auto", maxWidth: "100%" }}>
      <svg
        viewBox={`0 0 ${shape.width} ${shape.height}`}
        width={shape.width}
        height={shape.height}
        role="img"
        aria-label={`Agent graph: ${shape.nodes.map((n) => n.label).join(", ")}`}
        style={{ display: "block", maxWidth: "100%", height: "auto" }}
      >
        <defs>
          <marker
            id="graph-arrow"
            viewBox="0 0 8 8"
            refX="7"
            refY="4"
            markerWidth="7"
            markerHeight="7"
            orient="auto-start-reverse"
          >
            <path d="M 0 0 L 8 4 L 0 8 z" fill="var(--ink-faint)" />
          </marker>
        </defs>

        {shape.edges.map((e, i) => (
          <g key={`${e.source}->${e.target}-${i}`}>
            <path
              d={e.path}
              fill="none"
              stroke={e.conditional ? "var(--amber)" : "var(--ink-faint)"}
              strokeWidth={1.25}
              strokeDasharray={e.conditional ? "4 3" : undefined}
              markerEnd="url(#graph-arrow)"
              opacity={e.conditional ? 0.75 : 0.55}
            />
          </g>
        ))}

        {shape.nodes.map((n) => {
          const isActive = active === n.id;
          return (
            <g key={n.id}>
              <rect
                x={n.x}
                y={n.y}
                width={n.width}
                height={n.height}
                rx={n.terminal ? n.height / 2 : 5}
                fill={
                  isActive
                    ? "var(--amber-wash)"
                    : n.terminal
                      ? "var(--ground-inset)"
                      : "var(--ground-raised)"
                }
                stroke={isActive ? "var(--amber)" : "var(--rule)"}
                strokeWidth={isActive ? 1.5 : 1}
              />
              <text
                x={n.x + n.width / 2}
                y={n.y + n.height / 2}
                textAnchor="middle"
                dominantBaseline="central"
                fontFamily="var(--mono)"
                fontSize={n.terminal ? 10 : 11.5}
                letterSpacing={n.terminal ? "0.08em" : undefined}
                fill={
                  isActive
                    ? "var(--amber-bright)"
                    : n.terminal
                      ? "var(--ink-faint)"
                      : "var(--ink-muted)"
                }
              >
                {n.label}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}

/** A key for the diagram. Dashed amber means the edge is only sometimes taken. */
export function GraphLegend() {
  return (
    <div
      style={{
        display: "flex",
        gap: 16,
        fontSize: 11,
        color: "var(--ink-faint)",
        alignItems: "center",
        flexWrap: "wrap",
      }}
    >
      <span style={{ display: "flex", alignItems: "center", gap: 6 }}>
        <svg width="22" height="6" aria-hidden="true">
          <line x1="0" y1="3" x2="22" y2="3" stroke="var(--ink-faint)" strokeWidth="1.25" />
        </svg>
        always
      </span>
      <span style={{ display: "flex", alignItems: "center", gap: 6 }}>
        <svg width="22" height="6" aria-hidden="true">
          <line
            x1="0"
            y1="3"
            x2="22"
            y2="3"
            stroke="var(--amber)"
            strokeWidth="1.25"
            strokeDasharray="4 3"
          />
        </svg>
        only when a condition holds
      </span>
    </div>
  );
}
