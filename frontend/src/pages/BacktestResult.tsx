/**
 * A completed backtest.
 *
 * The one comparison this page exists to make is strategy versus buy-and-hold,
 * so the baseline is on every chart and in every table by default, never behind
 * a toggle. A strategy that beats the market is the interesting case and a
 * strategy that does not is the common one; both should be obvious at a glance.
 */

import { useEffect, useMemo, useState } from "react";
import { api } from "../api/client";
import type { AgentResult, BacktestResult as Result } from "../api/types";
import { Chart, type Series } from "../components/Chart";
import { MetricTile } from "../components/MetricTile";
import { TradeLog } from "../components/TradeLog";
import { ReasoningFeed } from "../components/ReasoningFeed";
import { Notice } from "./LiveArena";
import { compactMoney, money, percent, shortDate, signColor } from "../lib/format";

const SERIES_COLORS = ["var(--amber)", "var(--blue)", "var(--red)", "#9d8ec9", "#7fb5a3"];

interface Props {
  id: string;
  onBack: () => void;
}

export function BacktestResult({ id, onBack }: Props) {
  const [result, setResult] = useState<Result | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [focus, setFocus] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setResult(null);
    setError(null);
    api
      .backtestResult(id)
      .then((r) => {
        if (cancelled) return;
        setResult(r);
        setFocus(r.agents[0]?.agent_name ?? null);
      })
      .catch((e) => !cancelled && setError(e instanceof Error ? e.message : String(e)));
    return () => {
      cancelled = true;
    };
  }, [id]);

  const ranked = useMemo(() => {
    if (!result) return [];
    return [...result.agents].sort((a, b) => b.metrics.total_return - a.metrics.total_return);
  }, [result]);

  const equitySeries: Series[] = useMemo(() => {
    if (!result) return [];
    const toPoints = (agent: AgentResult) => agent.equity_curve.map((p) => ({ x: p.ts, y: p.equity }));

    // Baseline first and grey, so it reads as the reference rather than as a
    // fourth competitor.
    const series: Series[] = [
      {
        key: "baseline",
        label: "buy-and-hold",
        color: "var(--ink-dim)",
        points: toPoints(result.baseline),
        width: 2,
      },
    ];
    result.agents.forEach((agent, i) => {
      // A halted agent's curve is real up to the halt and merely held flat
      // afterwards; the chart draws that part dashed.
      const haltedAt = agent.rejection_counts.some(([code]) => code === "max_drawdown")
        ? findHaltPoint(agent)
        : undefined;
      series.push({
        key: agent.agent_name,
        label: agent.agent_name,
        color: SERIES_COLORS[i % SERIES_COLORS.length]!,
        points: toPoints(agent),
        dashedFrom: haltedAt,
      });
    });
    return series;
  }, [result]);

  const drawdownSeries: Series[] = useMemo(() => {
    if (!result) return [];
    const toPoints = (agent: AgentResult) => agent.equity_curve.map((p) => ({ x: p.ts, y: -p.drawdown }));
    return [
      { key: "baseline-dd", label: "buy-and-hold", color: "var(--ink-dim)", points: toPoints(result.baseline) },
      ...result.agents.map((agent, i) => ({
        key: `${agent.agent_name}-dd`,
        label: agent.agent_name,
        color: SERIES_COLORS[i % SERIES_COLORS.length]!,
        points: toPoints(agent),
      })),
    ];
  }, [result]);

  const focused = result?.agents.find((a) => a.agent_name === focus) ?? result?.agents[0];

  if (error) return <Notice title="Cannot show this backtest" body={error} />;
  if (!result) return <Notice title="Loading" body="Fetching the result…" />;

  const beat = result.agents.filter((a) => a.metrics.total_return > result.baseline.metrics.total_return);

  return (
    <div style={{ overflowY: "auto", flexGrow: 1 }}>
      {/* header */}
      <div
        style={{
          display: "flex",
          alignItems: "flex-end",
          justifyContent: "space-between",
          padding: "20px 26px 18px",
          borderBottom: "1px solid var(--rule)",
        }}
      >
        <div>
          <button onClick={onBack} className="label" style={{ marginBottom: 8, color: "var(--amber)" }}>
            ← all runs
          </button>
          <div className="serif" style={{ fontSize: 27 }}>
            {result.symbols.join(" · ")}{" "}
            <span style={{ color: "var(--ink-faint)", fontStyle: "italic" }}>
              — {result.agents.length} agents against buy-and-hold
            </span>
          </div>
          <div className="num" style={{ fontSize: 11, color: "var(--ink-label)", marginTop: 6 }}>
            {result.bars.toLocaleString()} {result.interval} bars · {shortDate(result.from_ts)} →{" "}
            {shortDate(result.to_ts)} · {money(result.starting_cash, 0)} each ·{" "}
            {result.fill_model.half_spread_bps}bp half-spread, {result.fill_model.taker_fee_bps}bp taker fee, impact{" "}
            {result.fill_model.impact_coef}, {result.fill_model.latency_ms}ms latency
          </div>
        </div>
        <div style={{ textAlign: "right" }}>
          <div className="label">engine</div>
          <div className="num" style={{ fontSize: 15, marginTop: 3 }}>
            {(result.elapsed_ms / 1000).toFixed(1)}s
          </div>
        </div>
      </div>

      {/* tiles */}
      <div
        style={{
          display: "grid",
          gridTemplateColumns: "repeat(auto-fit, minmax(160px, 1fr))",
          borderBottom: "1px solid var(--rule)",
        }}
      >
        <MetricTile
          label="best agent"
          detail={ranked[0]?.agent_name ?? "—"}
          value={ranked[0] ? percent(ranked[0].metrics.total_return, 1, true) : "—"}
          color={ranked[0] ? signColor(ranked[0].metrics.total_return) : undefined}
        />
        <MetricTile
          label="buy & hold"
          detail="baseline"
          value={percent(result.baseline.metrics.total_return, 1, true)}
          color={signColor(result.baseline.metrics.total_return)}
        />
        <MetricTile
          label="beat baseline"
          detail={`${beat.length} of ${result.agents.length}`}
          value={String(beat.length)}
          color={beat.length > 0 ? "var(--green)" : "var(--red)"}
        />
        <MetricTile
          label="total fills"
          detail="across agents"
          value={String(result.agents.reduce((n, a) => n + a.fills.length, 0))}
        />
        <MetricTile
          label="agent vs agent"
          detail="crossed fills"
          value={String(result.agents.reduce((n, a) => n + a.agent_vs_agent_fills, 0))}
          color="var(--amber)"
        />
        <MetricTile
          label="halted"
          detail="by the risk gate"
          value={String(result.agents.filter((a) => a.rejection_counts.some(([c]) => c === "max_drawdown")).length)}
          color="var(--red)"
          borderRight={false}
        />
      </div>

      {/* equity */}
      <div style={{ padding: "22px 26px 8px", borderBottom: "1px solid var(--rule)" }}>
        <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", marginBottom: 14 }}>
          <div style={{ display: "flex", alignItems: "baseline", gap: 12 }}>
            <span className="serif" style={{ fontSize: 19 }}>
              Equity
            </span>
            <span className="label">all through the same fill model</span>
          </div>
          <div style={{ display: "flex", gap: 18, flexWrap: "wrap" }}>
            {equitySeries.map((s) => (
              <div key={s.key} style={{ display: "flex", alignItems: "center", gap: 7 }}>
                <div style={{ width: 15, height: 2, background: s.color }} />
                <span className="label" style={{ color: "var(--ink-dim)" }}>
                  {s.label}
                </span>
              </div>
            ))}
          </div>
        </div>
        <Chart
          series={equitySeries}
          height={272}
          includeY={result.starting_cash}
          yFormat={compactMoney}
          xFormat={shortDate}
        />
      </div>

      {/* drawdown + results table */}
      <div style={{ display: "grid", gridTemplateColumns: "minmax(320px, 400px) minmax(0, 1fr)" }}>
        <div style={{ padding: "20px 24px", borderRight: "1px solid var(--rule)" }}>
          <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 12 }}>
            <span className="serif" style={{ fontSize: 17 }}>
              Drawdown
            </span>
            <span className="label">from the running peak</span>
          </div>
          <Chart series={drawdownSeries} height={158} yFormat={(v) => percent(v, 0)} includeY={0} />

          {focused && (
            <div style={{ marginTop: 20 }}>
              <div className="label" style={{ marginBottom: 11 }}>
                {focused.agent_name} · trade quality
              </div>
              <Stat label="Win rate" value={percent(focused.metrics.win_rate, 1)} bar={focused.metrics.win_rate} />
              <Stat
                label="Profit factor"
                value={focused.metrics.profit_factor === null ? "∞" : focused.metrics.profit_factor.toFixed(2)}
              />
              <Stat label="Avg win / avg loss" value={`${money(focused.metrics.avg_win)} / ${money(focused.metrics.avg_loss)}`} />
              <Stat label="Expectancy per trade" value={money(focused.metrics.expectancy)} color={signColor(focused.metrics.expectancy)} />
              <Stat label="LLM calls" value={`${focused.llm_calls} / ${focused.reasoning.length}`} />
              {focused.rejection_counts.length > 0 && (
                <div style={{ marginTop: 14 }}>
                  <div className="label" style={{ marginBottom: 8 }}>
                    refused by the risk gate
                  </div>
                  <div style={{ display: "flex", flexWrap: "wrap", gap: 5 }}>
                    {focused.rejection_counts.map(([code, count]) => (
                      <span
                        key={code}
                        className="num"
                        style={{
                          fontSize: 10,
                          padding: "3px 7px",
                          background: "var(--red-wash)",
                          color: "var(--red)",
                        }}
                      >
                        {code} × {count}
                      </span>
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>

        <div style={{ padding: "20px 26px", minWidth: 0 }}>
          <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 14 }}>
            <span className="serif" style={{ fontSize: 17 }}>
              Results
            </span>
            <span className="label">click a row to inspect that agent</span>
          </div>
          <ResultsTable
            baseline={result.baseline}
            agents={ranked}
            focus={focus}
            onFocus={setFocus}
            colorOf={(name) => {
              const index = result.agents.findIndex((a) => a.agent_name === name);
              return index < 0 ? "var(--ink-dim)" : SERIES_COLORS[index % SERIES_COLORS.length]!;
            }}
          />

          {focused && (
            <>
              <div style={{ display: "flex", alignItems: "baseline", gap: 12, margin: "24px 0 12px" }}>
                <span className="serif" style={{ fontSize: 17 }}>
                  Trade log
                </span>
                <span className="label">{focused.agent_name} · most recent</span>
              </div>
              <TradeLog fills={[...focused.fills].reverse()} limit={14} />

              <div style={{ display: "flex", alignItems: "baseline", gap: 12, margin: "24px 0 12px" }}>
                <span className="serif" style={{ fontSize: 17 }}>
                  Reasoning
                </span>
                <span className="label">{focused.agent_name} · decisions that produced an order</span>
              </div>
              <ReasoningFeed
                events={[...focused.reasoning]
                  .reverse()
                  .filter((e) => e.actions.some((a) => a !== "hold") || e.rejections.length > 0)
                  .slice(0, 12)}
                maxHeight={420}
              />
            </>
          )}
        </div>
      </div>
    </div>
  );
}

const TABLE_COLUMNS = "minmax(0,1fr) 82px 72px 76px 68px 72px 62px 56px";

function ResultsTable({
  baseline,
  agents,
  focus,
  onFocus,
  colorOf,
}: {
  baseline: AgentResult;
  agents: AgentResult[];
  focus: string | null;
  onFocus: (name: string) => void;
  colorOf: (name: string) => string;
}) {
  const Row = ({ agent, isBaseline }: { agent: AgentResult; isBaseline: boolean }) => {
    const m = agent.metrics;
    const halted = agent.rejection_counts.some(([c]) => c === "max_drawdown");
    return (
      <div
        onClick={() => !isBaseline && onFocus(agent.agent_name)}
        style={{
          display: "grid",
          gridTemplateColumns: TABLE_COLUMNS,
          alignItems: "center",
          padding: "12px 0",
          borderBottom: "1px solid var(--rule-soft)",
          background: isBaseline ? "var(--ground-raised)" : focus === agent.agent_name ? "var(--ground-inset)" : undefined,
          opacity: halted ? 0.66 : 1,
          cursor: isBaseline ? "default" : "pointer",
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: 9, minWidth: 0 }}>
          <div style={{ width: 3, height: 22, background: isBaseline ? "var(--ink-dim)" : colorOf(agent.agent_name) }} />
          <div style={{ minWidth: 0 }}>
            <div style={{ fontSize: 13, fontWeight: 600, overflow: "hidden", textOverflow: "ellipsis" }}>
              {agent.agent_name}
            </div>
            <div className="num" style={{ fontSize: 10, color: "var(--ink-faint)" }}>
              {agent.strategy}
              {halted ? " · halted" : ""}
            </div>
          </div>
        </div>
        <Cell value={percent(m.total_return, 1, true)} color={signColor(m.total_return)} />
        <Cell value={percent(m.cagr, 1)} color={signColor(m.cagr)} />
        <Cell value={percent(m.max_drawdown, 1)} color={m.max_drawdown > 0.4 ? "var(--red)" : undefined} />
        <Cell value={m.sharpe.toFixed(2)} color={signColor(m.sharpe)} />
        <Cell value={m.sortino.toFixed(2)} color={signColor(m.sortino)} />
        <Cell value={String(m.num_trades)} color="var(--ink-dim)" />
        <Cell value={(m.win_rate * 100).toFixed(0)} color="var(--ink-dim)" />
      </div>
    );
  };

  return (
    <div>
      <div style={{ display: "grid", gridTemplateColumns: TABLE_COLUMNS, paddingBottom: 9, borderBottom: "1px solid var(--rule)" }}>
        <div className="label">strategy</div>
        {["return", "cagr", "max dd", "sharpe", "sortino", "trades", "win%"].map((h) => (
          <div key={h} className="label" style={{ textAlign: "right" }}>
            {h}
          </div>
        ))}
      </div>
      <Row agent={baseline} isBaseline />
      {agents.map((agent) => (
        <Row key={agent.agent_name} agent={agent} isBaseline={false} />
      ))}
    </div>
  );
}

function Cell({ value, color }: { value: string; color?: string }) {
  return (
    <div className="num" style={{ fontSize: 13, textAlign: "right", color: color ?? "var(--ink)" }}>
      {value}
    </div>
  );
}

function Stat({ label, value, bar, color }: { label: string; value: string; bar?: number; color?: string }) {
  return (
    <div style={{ marginBottom: 9 }}>
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline" }}>
        <span style={{ fontSize: 12, color: "var(--ink-muted)" }}>{label}</span>
        <span className="num" style={{ fontSize: 13, color: color ?? "var(--ink)" }}>
          {value}
        </span>
      </div>
      {bar !== undefined && (
        <div style={{ height: 3, background: "var(--rule-faint)", marginTop: 5 }}>
          <div style={{ width: `${Math.min(100, bar * 100)}%`, height: 3, background: "var(--green)" }} />
        </div>
      )}
    </div>
  );
}

/** The x-position where an agent's equity stopped changing, i.e. where it was
 *  halted. Inferred rather than stored, because the equity curve is the record
 *  of what actually happened. */
function findHaltPoint(agent: AgentResult): number | undefined {
  const curve = agent.equity_curve;
  if (curve.length < 3) return undefined;
  const last = curve[curve.length - 1]!.equity;
  for (let i = curve.length - 1; i > 0; i--) {
    if (Math.abs(curve[i]!.equity - last) > 1e-6) {
      return curve[Math.min(i + 1, curve.length - 1)]!.ts;
    }
  }
  return undefined;
}
