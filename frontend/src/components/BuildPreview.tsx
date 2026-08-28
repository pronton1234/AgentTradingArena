/**
 * A short run of the agent as it stands, beside the code that produced it.
 *
 * The builder's loop is describe, watch, change, watch. Without this the middle
 * step is missing: you get a module and a graph, both of which look plausible
 * whether or not the strategy does anything. A three-month run over a couple of
 * dozen names answers the two questions worth asking before committing to a
 * real backtest — does it trade at all, and does it beat holding.
 *
 * Deliberately small. The point is a loop that feels immediate, and a preview
 * that took as long as a real backtest would just be a real backtest in the
 * wrong place.
 */

import { useEffect, useRef, useState } from "react";
import { ApiError, api } from "../api/client";
import { DecisionReplay } from "./DecisionReplay";
import { identityFor } from "../lib/agents";
import { percent } from "../lib/format";
import type { BacktestResult } from "../api/types";

/** Where a preview runs. Small enough to be quick, wide enough to need choosing. */
const PREVIEW_UNIVERSE = "tech";
const PREVIEW_MONTHS = 3;

type State =
  | { kind: "idle" }
  | { kind: "running" }
  | { kind: "done"; result: BacktestResult }
  | { kind: "failed"; message: string };

export function BuildPreview({ code, ok }: { code: string; ok: boolean }) {
  const [state, setState] = useState<State>({ kind: "idle" });

  // Only the newest preview counts. A result for code that has since been
  // edited is worse than no result — it describes something that no longer
  // exists, and it looks exactly like a result that does.
  const generation = useRef(0);

  useEffect(() => {
    if (!ok || !code.trim()) {
      setState({ kind: "idle" });
      return;
    }
    const mine = ++generation.current;
    let cancelled = false;

    const run = async () => {
      setState({ kind: "running" });
      const to = new Date();
      const from = new Date(to);
      from.setMonth(from.getMonth() - PREVIEW_MONTHS);

      try {
        const session = await api.submitBacktest({
          universe: PREVIEW_UNIVERSE,
          interval: "1d",
          from: from.toISOString().slice(0, 10),
          to: to.toISOString().slice(0, 10),
          starting_cash: 100_000,
          // No model calls: a preview that spends somebody's key on every
          // keystroke is a preview nobody leaves switched on.
          llm_every_n: 0,
          agents: [{ name: "draft", code }],
        });

        // Poll until it lands. Short runs finish in seconds; the guard is
        // against a queue that is busy, not against a long computation.
        for (let i = 0; i < 40; i++) {
          if (cancelled || generation.current !== mine) return;
          const status = await api.backtest(session.id);
          if (status.status === "failed") {
            setState({ kind: "failed", message: status.error || "the run did not finish" });
            return;
          }
          if (status.status === "done") {
            const result = await api.backtestResult(session.id);
            if (cancelled || generation.current !== mine) return;
            setState({ kind: "done", result });
            return;
          }
          await new Promise((r) => setTimeout(r, 1200));
        }
        if (!cancelled && generation.current === mine) {
          setState({ kind: "failed", message: "the preview is taking longer than usual" });
        }
      } catch (e) {
        if (cancelled || generation.current !== mine) return;
        setState({
          kind: "failed",
          message:
            e instanceof ApiError && e.isPaywall
              ? "Previews are part of Pro."
              : e instanceof Error
                ? e.message
                : String(e),
        });
      }
    };

    void run();
    return () => {
      cancelled = true;
    };
  }, [code, ok]);

  if (state.kind === "idle") {
    return (
      <Frame>
        <span style={{ color: "var(--ink-faint)" }}>
          A short run appears here once the agent compiles.
        </span>
      </Frame>
    );
  }

  if (state.kind === "running") {
    return (
      <Frame>
        <span style={{ color: "var(--ink-dim)" }}>
          Running three months over {PREVIEW_UNIVERSE}…
        </span>
      </Frame>
    );
  }

  if (state.kind === "failed") {
    return (
      <Frame>
        <span style={{ color: "var(--red)" }}>{state.message}</span>
      </Frame>
    );
  }

  const { result } = state;
  const agent = result.agents[0];
  if (!agent) {
    return (
      <Frame>
        <span style={{ color: "var(--ink-faint)" }}>The run produced no agent.</span>
      </Frame>
    );
  }

  const mine = agent.metrics.total_return;
  const hold = result.baseline.metrics.total_return;
  const beat = mine > hold;
  const traded = agent.fills.length > 0;

  return (
    <div style={{ border: "1px solid var(--rule-soft)", borderRadius: 9, overflow: "hidden" }}>
      <div
        style={{
          display: "flex",
          alignItems: "baseline",
          gap: 10,
          padding: "9px 13px",
          borderBottom: "1px solid var(--rule-faint)",
          background: "var(--ground-raised)",
          flexWrap: "wrap",
        }}
      >
        <span className="label" style={{ fontSize: 10, color: "var(--ink-label)" }}>
          three months · {result.symbols.length} markets
        </span>
        <span style={{ flex: 1 }} />
        {/* The verdict, not the number. "Did it beat holding" is the question
            somebody is actually asking of a draft. */}
        {!traded ? (
          <span style={{ fontSize: 12.5, color: "var(--amber)" }}>
            it never traded
          </span>
        ) : (
          <span style={{ fontSize: 12.5, color: beat ? "var(--green)" : "var(--red)" }}>
            {beat ? "beat" : "lost to"} holding · {percent(mine, 1, true)} against{" "}
            {percent(hold, 1, true)}
          </span>
        )}
      </div>
      <div style={{ padding: "12px 13px" }}>
        <DecisionReplay
          agents={[
            {
              id: agent.agent_id,
              label: agent.agent_name,
              color: identityFor(agent.agent_name).color,
              result: agent,
            },
          ]}
          baseline={result.baseline}
          startingCash={result.starting_cash}
          height={170}
        />
      </div>
    </div>
  );
}

function Frame({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        border: "1px solid var(--rule-soft)",
        borderRadius: 9,
        padding: "18px 14px",
        fontSize: 12.5,
        background: "var(--ground-raised)",
      }}
    >
      {children}
    </div>
  );
}
