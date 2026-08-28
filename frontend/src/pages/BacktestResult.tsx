/**
 * A completed backtest.
 *
 * The one comparison this page exists to make is strategy versus buy-and-hold,
 * so the baseline is on every chart and in every table by default, never behind
 * a toggle. A strategy that beats the market is the interesting case and a
 * strategy that does not is the common one; both should be obvious at a glance.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { api } from "../api/client";
import type {
  AgentResult, BacktestResult as Result, CandleInterval, CandleSet, Fill, ReasoningEvent,
} from "../api/types";
import { AgentXray } from "../components/AgentXray";
import { CandleChart, type TradeMarker } from "../components/CandleChart";
import { Chart, type Series } from "../components/Chart";
import { ChartControls } from "../components/ChartControls";
import { MetricTile } from "../components/MetricTile";
import { TradeLog } from "../components/TradeLog";
import { ReasoningFeed } from "../components/ReasoningFeed";
import { TERMS, Tooltip } from "../components/Tooltip";
import { identityFor } from "../lib/agents";
import { DecisionReplay } from "../components/DecisionReplay";
import { Notice } from "./LiveArena";
import { compactMoney, money, percent, shortDate, signColor } from "../lib/format";

interface Props {
  id: string;
  onBack: () => void;
}

export function BacktestResult({ id, onBack }: Props) {
  const [result, setResult] = useState<Result | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [focus, setFocus] = useState<string | null>(null);

  // The market the agents actually traded, alongside what it did to them.
  //
  // A backtest used to show only equity curves, which answer "how much" and
  // never "why" — the trades and the prices that provoked them were the whole
  // story and were nowhere on the page.
  const [priceSymbol, setPriceSymbol] = useState<string | null>(null);
  const [priceInterval, setPriceInterval] = useState<CandleInterval>("1d");
  const [priceBars, setPriceBars] = useState<CandleSet | null>(null);
  const [xray, setXray] = useState<{ fill: Fill; event?: ReasoningEvent } | null>(null);

  // A run submitted a moment ago has no result yet. Polling here rather than
  // making the caller wait means "run" can navigate straight to the page that
  // will show the answer, instead of parking on a spinner and then moving.
  const [status, setStatus] = useState<string>("");

  useEffect(() => {
    let cancelled = false;
    let timer = 0;

    const poll = async () => {
      try {
        const session = await api.backtest(id);
        if (cancelled) return;
        setStatus(session.status);
        if (session.status === "failed") {
          setError(session.error || "the run failed");
          return;
        }
        if (session.status !== "done") {
          timer = window.setTimeout(poll, 1500);
          return;
        }
        const r = await api.backtestResult(id);
        if (cancelled) return;
        setResult(r);
        setFocus(r.agents[0]?.agent_name ?? null);
        setPriceSymbol(r.symbols[0] ?? null);
        setPriceInterval(intervalOf(r.interval));
      } catch (e) {
        if (!cancelled) setError(e instanceof Error ? e.message : String(e));
      }
    };

    setResult(null);
    setError(null);
    setStatus("");
    poll();
    return () => {
      cancelled = true;
      if (timer) window.clearTimeout(timer);
    };
  }, [id]);


  useEffect(() => {
    if (!result || !priceSymbol) return;
    const abort = new AbortController();
    // Bounded by the run's own window, not a named range: the chart has to
    // cover exactly what was traded or the markers fall outside it.
    api
      .candlesBetween(priceSymbol, priceInterval, result.from_ts, result.to_ts, abort.signal)
      .then((set) => { if (!abort.signal.aborted) setPriceBars(set); })
      .catch(() => { if (!abort.signal.aborted) setPriceBars(null); });
    return () => abort.abort();
  }, [result, priceSymbol, priceInterval]);

  const ranked = useMemo(() => {
    if (!result) return [];
    return [...result.agents].sort((a, b) => b.metrics.total_return - a.metrics.total_return);
  }, [result]);

  const priceMarkers: TradeMarker[] = useMemo(() => {
    if (!result || !priceSymbol) return [];
    // One agent at a time. Ninety markers from three agents on one chart is a
    // smear; the focused agent's trades are the ones being read.
    const agent = result.agents.find((a) => a.agent_name === focus) ?? result.agents[0];
    if (!agent) return [];
    return agent.fills
      .filter((f) => f.symbol === priceSymbol)
      .map((f) => ({
        ts: f.ts,
        price: f.price,
        side: (f.side === "buy" ? "buy" : "sell") as "buy" | "sell",
        agentId: agent.agent_id,
        agentName: agent.agent_name,
        colour: identityFor(agent.strategy).color,
        detail: { ...f, agent_id: agent.agent_id },
      }));
  }, [result, focus, priceSymbol]);

  const openXray = useCallback((marker: TradeMarker) => {
    const fill = marker.detail as Fill;
    const agent = result?.agents.find((a) => a.agent_id === fill.agent_id);
    const event = (agent?.reasoning ?? [])
      .filter((e) => e.ts <= fill.ts + 1e9)
      .sort((a, b) => Math.abs(a.ts - fill.ts) - Math.abs(b.ts - fill.ts))[0];
    setXray({ fill, event });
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
    result.agents.forEach((agent) => {
      // A halted agent's curve is real up to the halt and merely held flat
      // afterwards; the chart draws that part dashed.
      const haltedAt = agent.rejection_counts.some(([code]) => code === "max_drawdown")
        ? findHaltPoint(agent)
        : undefined;
      series.push({
        key: agent.agent_name,
        label: agent.agent_name,
        color: identityFor(agent.strategy).color,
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
      ...result.agents.map((agent) => ({
        key: `${agent.agent_name}-dd`,
        label: agent.agent_name,
        color: identityFor(agent.strategy).color,
        points: toPoints(agent),
      })),
    ];
  }, [result]);

  const focused = result?.agents.find((a) => a.agent_name === focus) ?? result?.agents[0];

  if (error) return <Notice title="That run did not finish" body={error} />;
  if (!result) {
    // Distinguish "still running" from "fetching a finished one": a run that
    // takes twenty seconds looks broken if the page just says "loading".
    return status === "queued" || status === "running" ? (
      <Notice
        title="Running…"
        body="Replaying every bar through the same engine the live arena uses. This usually takes a few seconds."
      />
    ) : (
      <Notice title="Loading" body="Fetching the result…" />
    );
  }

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
              — {result.agents.length} {result.agents.length === 1 ? "agent" : "agents"} against
              buy-and-hold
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

      {/* the verdict, before any numbers */}
      <Verdict result={result} ranked={ranked} />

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
          label="just holding"
          detail="bought day one"
          value={percent(result.baseline.metrics.total_return, 1, true)}
          color={signColor(result.baseline.metrics.total_return)}
        />
        <MetricTile
          label="beat holding"
          detail={`of ${result.agents.length} ${result.agents.length === 1 ? "agent" : "agents"}`}
          value={String(beat.length)}
          color={beat.length > 0 ? "var(--green)" : "var(--red)"}
        />
        <MetricTile
          label="orders filled"
          detail="across agents"
          value={String(result.agents.reduce((n, a) => n + a.fills.length, 0))}
        />
        <MetricTile
          label="traded each other"
          detail="not the exchange"
          value={String(result.agents.reduce((n, a) => n + a.agent_vs_agent_fills, 0))}
          color="var(--amber)"
        />
        <MetricTile
          label="stopped early"
          detail="hit a risk limit"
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
            <span className="label">the dotted line is where each started</span>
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

      {/* watch it decide */}
      <div style={{ padding: "20px 26px", borderBottom: "1px solid var(--rule)" }}>
        <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 12 }}>
          <span className="serif" style={{ fontSize: 19 }}>
            Watch it decide
          </span>
          <span className="label">
            what it owned, and what it said, bar by bar
          </span>
        </div>
        <DecisionReplay
          agents={result.agents.map((a) => ({
            id: a.agent_id,
            label: a.agent_name,
            color: identityFor(a.agent_name).color,
            result: a,
          }))}
          baseline={result.baseline}
          startingCash={result.starting_cash}
          height={230}
        />
      </div>

      {/* the market itself, and where this agent traded it */}
      <div style={{ borderTop: "1px solid var(--rule)" }}>
        <div
          style={{
            display: "flex",
            alignItems: "baseline",
            gap: 12,
            padding: "18px 24px 8px",
            flexWrap: "wrap",
          }}
        >
          <span className="serif" style={{ fontSize: 17 }}>
            The market
          </span>
          <span className="label">
            every trade {focus ?? "this agent"} made, on the bar that caused it — click one
          </span>
          <span style={{ flex: 1 }} />
          {result.symbols.length > 1 && (
            <div style={{ display: "flex", gap: 1 }}>
              {result.symbols.map((sym) => (
                <button
                  key={sym}
                  onClick={() => setPriceSymbol(sym)}
                  style={{
                    fontSize: 11,
                    padding: "3px 9px",
                    borderRadius: 3,
                    fontFamily: "var(--mono)",
                    color: sym === priceSymbol ? "var(--ground)" : "var(--ink-dim)",
                    background: sym === priceSymbol ? "var(--amber)" : "transparent",
                  }}
                >
                  {sym}
                </button>
              ))}
            </div>
          )}
        </div>

        <ChartControls
          interval={priceInterval}
          range="max"
          available={priceBars?.available ?? []}
          onInterval={setPriceInterval}
          // The window is fixed to the run: changing it would show bars the
          // agents never saw.
          onRange={() => {}}
        />

        <CandleChart
          bars={priceBars?.bars ?? []}
          markers={priceMarkers}
          onMarkerClick={openXray}
          height={340}
          emptyMessage={`No bars available for ${priceSymbol ?? "this symbol"} over the tested window.`}
        />
      </div>

      {/* drawdown + results table */}
      <div style={{ display: "grid", gridTemplateColumns: "minmax(320px, 400px) minmax(0, 1fr)" }}>
        <div style={{ padding: "20px 24px", borderRight: "1px solid var(--rule)" }}>
          <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 12 }}>
            <span className="serif" style={{ fontSize: 17 }}>
              Drawdown
            </span>
            <span className="label">how far below its best each fell</span>
          </div>
          <Chart series={drawdownSeries} height={158} yFormat={(v) => percent(v, 0)} includeY={0} />

          {focused && (
            <div style={{ marginTop: 20 }}>
              <div className="label" style={{ marginBottom: 11 }}>
                {focused.agent_name} · how its trades went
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
            <span className="label">click an agent for its trades and reasoning</span>
          </div>
          <ResultsTable
            baseline={result.baseline}
            agents={ranked}
            focus={focus}
            onFocus={setFocus}
            colorOf={(name) => {
              const agent = result.agents.find((a) => a.agent_name === name);
              return agent ? identityFor(agent.strategy).color : "var(--ink-dim)";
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
              />
            </>
          )}
        </div>
      </div>

      {xray && <AgentXray fill={xray.fill} event={xray.event} onClose={() => setXray(null)} />}
    </div>
  );
}

/**
 * The answer, in a sentence, before any table.
 *
 * A results page that opens with eight columns of statistics makes the reader
 * do the work of finding the conclusion. The conclusion is usually short and
 * usually the same: holding beat everything. Say it, then show the evidence.
 */
function Verdict({ result, ranked }: { result: Result; ranked: AgentResult[] }) {
  const baseline = result.baseline.metrics.total_return;
  const beat = result.agents.filter((a) => a.metrics.total_return > baseline);
  const best = ranked[0];
  const halted = result.agents.filter((a) => a.rejection_counts.some(([c]) => c === "max_drawdown"));

  let headline: string;
  let tone: string;
  if (beat.length === 0) {
    headline = `Nobody beat simply holding, which returned ${percent(baseline, 1, true)}.`;
    tone = "var(--ink)";
  } else if (beat.length === 1) {
    headline = `${beat[0]!.agent_name} beat holding — ${percent(beat[0]!.metrics.total_return, 1, true)} against ${percent(baseline, 1, true)}.`;
    tone = "var(--green)";
  } else {
    headline = `${beat.length} of ${result.agents.length} ${
      result.agents.length === 1 ? "agent" : "agents"
    } beat holding's ${percent(baseline, 1, true)}.`;
    tone = "var(--green)";
  }

  const detail: string[] = [];
  if (best && beat.length === 0) {
    detail.push(`${best.agent_name} did best of the four at ${percent(best.metrics.total_return, 1, true)}`);
  }
  if (halted.length > 0) {
    detail.push(
      `${halted.map((a) => a.agent_name).join(" and ")} ${halted.length === 1 ? "was" : "were"} stopped early for losing too much`,
    );
  }
  const crossed = result.agents.reduce((n, a) => n + a.agent_vs_agent_fills, 0);
  if (crossed > 0) {
    detail.push(`${crossed} ${crossed === 1 ? "trade" : "trades"} happened between the agents themselves`);
  }

  return (
    <div style={{ padding: "24px 26px", borderBottom: "1px solid var(--rule)", background: "var(--ground-raised)" }}>
      <p className="serif" style={{ fontSize: 22, lineHeight: 1.3, margin: 0, color: tone, maxWidth: "34ch" }}>
        {headline}
      </p>
      {detail.length > 0 && (
        <p style={{ fontSize: 13, color: "var(--ink-dim)", marginTop: 10, lineHeight: 1.6, maxWidth: "70ch" }}>
          {detail.join(". ")}.
        </p>
      )}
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
        {[
          ["return", TERMS.return],
          ["per year", TERMS.cagr],
          ["worst dip", TERMS.maxDrawdown],
          ["sharpe", TERMS.sharpe],
          ["sortino", TERMS.sortino],
          ["trades", TERMS.trades],
          ["win%", TERMS.winRate],
        ].map(([h, term]) => (
          <div key={h} className="label" style={{ textAlign: "right" }}>
            <Tooltip term={term!} below>{h}</Tooltip>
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
/** The chart resolution that matches the run's own bars. */
function intervalOf(runInterval: string): CandleInterval {
  switch (runInterval) {
    case "1m": return "1m";
    case "5m": return "5m";
    case "15m": return "15m";
    case "1h": return "1h";
    default: return "1d";
  }
}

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
