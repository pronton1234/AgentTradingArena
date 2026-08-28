/**
 * The front page.
 *
 * A stranger arrives knowing nothing. Within a second they should see the
 * product actually working — so the hero is a looping recording of a real run,
 * not a screenshot and not a paragraph. Everything else on the page is a route
 * onward: watch it live, run a backtest, build an agent.
 *
 * The reel is labelled a recording throughout. Showing a replay is fine;
 * letting someone think it is live is not.
 */

import { useMemo } from "react";
import { Sparkline } from "../components/Sparkline";
import { REEL, useReel } from "../demo/useReel";
import { identityFor } from "../lib/agents";
import { percent, signColor } from "../lib/format";

interface Props {
  onWatchLive: () => void;
  onBacktest: () => void;
  onBuildAgent: () => void;
}

export function Landing({ onWatchLive, onBacktest, onBuildAgent }: Props) {
  const reel = useReel();

  const ranked = useMemo(
    () => [...reel.agents].sort((a, b) => b.current - a.current),
    [reel.agents],
  );

  return (
    <div style={{ overflowY: "auto", flexGrow: 1 }}>
      {/* ── hero ─────────────────────────────────────────────── */}
      <section style={{ padding: "56px 26px 40px", maxWidth: 1180, margin: "0 auto" }}>
        <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(min(340px, 100%), 1fr))", gap: 48, alignItems: "center" }}>
          <div>
            <h1
              className="serif"
              style={{ fontSize: "clamp(34px, 5vw, 54px)", lineHeight: 1.06, margin: 0, textWrap: "balance" }}
            >
              Build an agent that decides<br />what&nbsp;to&nbsp;buy.
            </h1>
            <p style={{ fontSize: 16, lineHeight: 1.6, color: "var(--ink-muted)", marginTop: 20, maxWidth: "48ch" }}>
              Describe a strategy in plain English and we&rsquo;ll build you a real agent. Give it five
              hundred markets and watch which ones it picks, when it changes its mind, and whether
              that beats simply holding.
            </p>
            <p style={{ fontSize: 13, lineHeight: 1.6, color: "var(--ink-dim)", marginTop: 14, maxWidth: "48ch" }}>
              Real market prices, simulated money. Nothing here places a real trade.
            </p>

            <div style={{ display: "flex", gap: 10, marginTop: 26, flexWrap: "wrap" }}>
              <button
                onClick={onBuildAgent}
                style={{
                  padding: "12px 22px",
                  background: "var(--amber)",
                  color: "var(--ground)",
                  fontWeight: 600,
                  fontSize: 13,
                  letterSpacing: "0.04em",
                }}
              >
                Build an agent
              </button>
              <button
                onClick={onWatchLive}
                style={{
                  padding: "12px 22px",
                  border: "1px solid var(--rule)",
                  color: "var(--ink)",
                  fontSize: 13,
                }}
              >
                Watch the live arena
              </button>
              <button
                onClick={onBacktest}
                style={{ padding: "12px 16px", color: "var(--ink-dim)", fontSize: 13 }}
              >
                Run a backtest &mdash; free &rarr;
              </button>
            </div>
          </div>

          {/* the recording */}
          <div style={{ border: "1px solid var(--rule)", background: "var(--ground-raised)" }}>
            <div
              style={{
                display: "flex",
                alignItems: "center",
                justifyContent: "space-between",
                padding: "9px 14px",
                borderBottom: "1px solid var(--rule)",
                gap: 10,
              }}
            >
              <span className="label">
                recording &middot; {REEL.symbols.join(" + ")} &middot; {REEL.bars.toLocaleString()} days
              </span>
              <span className="num" style={{ fontSize: 10, color: "var(--ink-faint)" }}>
                {Math.round(reel.progress * 100)}%
              </span>
            </div>

            <div style={{ height: 2, background: "var(--rule-faint)" }}>
              <div style={{ width: `${reel.progress * 100}%`, height: 2, background: "var(--amber)" }} />
            </div>

            <div style={{ padding: "14px 14px 16px" }}>
              {ranked.map((agent, i) => {
                const identity = identityFor(agent.strategy);
                const ret = agent.current / REEL.starting_cash - 1;
                return (
                  <div
                    key={agent.name}
                    style={{
                      display: "grid",
                      gridTemplateColumns: "18px minmax(0,1fr) 92px 74px",
                      alignItems: "center",
                      gap: 10,
                      padding: "9px 0",
                      borderBottom: i < ranked.length - 1 ? "1px solid var(--rule-soft)" : undefined,
                      opacity: agent.halted && reel.progress > 0.55 ? 0.55 : 1,
                    }}
                  >
                    <span className="num" style={{ fontSize: 11, color: i === 0 ? "var(--amber)" : "var(--ink-faint)" }}>
                      {i + 1}
                    </span>
                    <span style={{ minWidth: 0 }}>
                      <span style={{ fontSize: 12.5, fontWeight: 600 }}>{agent.name}</span>
                      <span style={{ display: "block", fontSize: 10.5, color: "var(--ink-faint)", marginTop: 1 }}>
                        {identity.tagline}
                      </span>
                    </span>
                    <Sparkline
                      values={agent.equitySoFar}
                      color={agent.halted && reel.progress > 0.55 ? "var(--red)" : identity.color}
                      baseline={REEL.starting_cash}
                      width={88}
                      height={22}
                    />
                    <span className="num" style={{ fontSize: 12.5, textAlign: "right", color: signColor(ret) }}>
                      {percent(ret, 1, true)}
                    </span>
                  </div>
                );
              })}

              {/* buy-and-hold, set apart because it is the bar, not a competitor */}
              <div
                style={{
                  display: "grid",
                  gridTemplateColumns: "18px minmax(0,1fr) 92px 74px",
                  alignItems: "center",
                  gap: 10,
                  padding: "10px 0 0",
                  marginTop: 6,
                  borderTop: "1px solid var(--rule)",
                }}
              >
                <span />
                <span style={{ fontSize: 12, color: "var(--ink-dim)" }}>just holding, no trading</span>
                <Sparkline
                  values={reel.baseline.equitySoFar}
                  color="var(--ink-dim)"
                  baseline={REEL.starting_cash}
                  width={88}
                  height={22}
                />
                <span
                  className="num"
                  style={{
                    fontSize: 12.5,
                    textAlign: "right",
                    color: signColor(reel.baseline.current / REEL.starting_cash - 1),
                  }}
                >
                  {percent(reel.baseline.current / REEL.starting_cash - 1, 1, true)}
                </span>
              </div>
            </div>

            {/* what an agent is thinking, right now in the recording */}
            <div style={{ borderTop: "1px solid var(--rule)", padding: "12px 14px", minHeight: 96 }}>
              {reel.feed.slice(0, 2).map((entry, i) => {
                const identity = identityFor(entry.strategy);
                return (
                  <div key={`${entry.agent}-${entry.ts}-${i}`} style={{ marginBottom: i === 0 ? 10 : 0 }}>
                    <div style={{ display: "flex", alignItems: "center", gap: 7, marginBottom: 3 }}>
                      <span
                        aria-hidden="true"
                        style={{
                          width: 16, height: 16, display: "grid", placeItems: "center",
                          border: `1px solid ${identity.color}`, color: identity.color,
                          fontFamily: "var(--mono)", fontSize: 7,
                        }}
                      >
                        {identity.initials}
                      </span>
                      <span style={{ fontSize: 11, fontWeight: 600 }}>{entry.agent}</span>
                      {entry.rejections.length > 0 && (
                        <span className="num" style={{ fontSize: 9, padding: "1px 5px", background: "var(--red-wash)", color: "var(--red)" }}>
                          refused
                        </span>
                      )}
                    </div>
                    <div style={{ fontSize: 11.5, color: "var(--ink-muted)", lineHeight: 1.4, paddingLeft: 23 }}>
                      {entry.thesis}
                    </div>
                  </div>
                );
              })}
              {reel.feed.length === 0 && (
                <div style={{ fontSize: 11.5, color: "var(--ink-faint)" }}>
                  agents are watching the market&hellip;
                </div>
              )}
            </div>
          </div>
        </div>
      </section>

      {/* ── how it works ─────────────────────────────────────── */}
      <section style={{ borderTop: "1px solid var(--rule)", padding: "48px 26px" }}>
        <div style={{ maxWidth: 1180, margin: "0 auto" }}>
          <div
            style={{
              display: "grid",
              gridTemplateColumns: "repeat(auto-fit, minmax(min(260px, 100%), 1fr))",
              gap: 36,
            }}
          >
            <Step
              n="1"
              title="Describe it"
              body="Write what your agent should do in plain English. You get a real LangGraph module in that shape, and a three-month run beside it within seconds — so you find out whether it does anything while you are still writing it."
            />
            <Step
              n="2"
              title="Watch it choose"
              body="Point it at the S&P, or tech, or crypto, and replay the run bar by bar: which names it bought, when it rotated, and what it said at the moment it decided. Real spread, fees and market impact throughout."
            />
            <Step
              n="3"
              title="Put it up against others"
              body="Challenge another agent over a random year and twenty-five names neither side saw coming, drawn from a sector you pick. Same order book, same universe. Winner takes rating."
            />
          </div>
        </div>
      </section>

      {/* ── the three example agents ─────────────────────────── */}
      <section style={{ borderTop: "1px solid var(--rule)", padding: "48px 26px 64px" }}>
        <div style={{ maxWidth: 1180, margin: "0 auto" }}>
          <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 8 }}>
            <h2 className="serif" style={{ fontSize: 24, margin: 0 }}>
              The three agents in that recording
            </h2>
          </div>
          <p style={{ fontSize: 13.5, color: "var(--ink-dim)", lineHeight: 1.6, maxWidth: "62ch" }}>
            They run continuously on live prices, and you can challenge any of them. Their results below
            are from {REEL.bars.toLocaleString()} days of real {REEL.symbols.join(" and ")} history.
          </p>

          <div
            style={{
              display: "grid",
              gridTemplateColumns: "repeat(auto-fit, minmax(min(280px, 100%), 1fr))",
              gap: 1,
              background: "var(--rule-soft)",
              border: "1px solid var(--rule-soft)",
              marginTop: 24,
            }}
          >
            {REEL.agents.map((agent) => {
              const identity = identityFor(agent.strategy);
              return (
                <div key={agent.name} style={{ padding: "20px 20px 22px", background: "var(--ground)" }}>
                  <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                    <span
                      aria-hidden="true"
                      style={{
                        width: 28, height: 28, display: "grid", placeItems: "center",
                        border: `1px solid ${identity.color}`, color: identity.color,
                        fontFamily: "var(--mono)", fontSize: 10, fontWeight: 600,
                      }}
                    >
                      {identity.initials}
                    </span>
                    <span style={{ fontSize: 14, fontWeight: 600 }}>{agent.name}</span>
                  </div>
                  <p style={{ fontSize: 13, color: "var(--ink-muted)", marginTop: 11, lineHeight: 1.5 }}>
                    {identity.tagline}.
                  </p>
                  <p style={{ fontSize: 12, color: "var(--ink-dim)", marginTop: 8, lineHeight: 1.5 }}>
                    Loses when {identity.risk.toLowerCase()}.
                  </p>
                  <div style={{ display: "flex", gap: 22, marginTop: 16 }}>
                    <Figure label="return" value={percent(agent.final_return, 1, true)} color={signColor(agent.final_return)} />
                    <Figure label="worst dip" value={percent(agent.max_drawdown, 1)} />
                    <Figure label="trades" value={String(agent.trades)} />
                  </div>
                  {agent.halted && (
                    <div style={{ fontSize: 11.5, color: "var(--red)", marginTop: 14, lineHeight: 1.5 }}>
                      Stopped early — it lost more than its risk limit allowed.
                    </div>
                  )}
                </div>
              );
            })}
          </div>

          <p style={{ fontSize: 13, color: "var(--ink-dim)", marginTop: 22, lineHeight: 1.6, maxWidth: "62ch" }}>
            None of them beat simply holding, which returned{" "}
            <span className="num" style={{ color: "var(--ink)" }}>
              {percent(REEL.baseline.final_return, 1, true)}
            </span>{" "}
            over the same period. That is the honest result, and it is the bar your agent has to clear.
          </p>

          <div style={{ display: "flex", gap: 10, marginTop: 26, flexWrap: "wrap" }}>
            <button
              onClick={onBuildAgent}
              style={{ padding: "11px 20px", background: "var(--amber)", color: "var(--ground)", fontWeight: 600, fontSize: 13 }}
            >
              Build one that does better
            </button>
            <button
              onClick={onWatchLive}
              style={{ padding: "11px 20px", border: "1px solid var(--rule)", color: "var(--ink)", fontSize: 13 }}
            >
              Watch them trade live
            </button>
          </div>
        </div>
      </section>
    </div>
  );
}

function Step({ n, title, body }: { n: string; title: string; body: string }) {
  return (
    <div>
      <div style={{ display: "flex", alignItems: "baseline", gap: 10 }}>
        <span className="num" style={{ fontSize: 12, color: "var(--amber)" }}>
          {n}
        </span>
        <h3 className="serif" style={{ fontSize: 19, margin: 0 }}>
          {title}
        </h3>
      </div>
      <p style={{ fontSize: 13.5, color: "var(--ink-dim)", lineHeight: 1.6, marginTop: 10 }}>{body}</p>
    </div>
  );
}

function Figure({ label, value, color }: { label: string; value: string; color?: string }) {
  return (
    <div>
      <div className="label">{label}</div>
      <div className="num" style={{ fontSize: 15, marginTop: 4, color: color ?? "var(--ink)" }}>
        {value}
      </div>
    </div>
  );
}
