/**
 * A prediction market, shown the way a prediction market wants to be shown.
 *
 * The trading terminal is built around an instrument with a price: a ticker, a
 * candlestick, a bar width. None of that is the right frame here. A Kalshi
 * contract is a *question* with a set of outcomes, and its price is the
 * market's probability for one of them — so the question is the headline, the
 * probability is the number, the other outcomes are part of the answer, and the
 * resolution rules are the thing that ultimately decides who was right.
 *
 * Drawing it as candles was not merely ugly. Most periods in a thin contract
 * have no trade at all, so a bar chart of them is mostly flat one-pixel
 * artefacts implying a range that never existed.
 */

import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Candle, CandleInterval, CandleSet, EventMarket, Reach } from "../api/types";
import { CandleChart } from "./CandleChart";
import { compact, probability } from "../lib/format";

/** Kalshi quotes in cents; a probability and a price are the same number here. */
function cents(v: number): string {
  return `${Math.round(v * 100)}¢`;
}

export function EventMarketPanel({
  ticker,
  candles,
  bars,
  loadingBars,
  barsError,
  interval,
  range,
  onInterval,
  onRange,
  onPick,
}: {
  ticker: string;
  candles: CandleSet | null;
  bars: Candle[];
  loadingBars: boolean;
  barsError: string | null;
  interval: CandleInterval;
  range: string;
  onInterval: (i: CandleInterval) => void;
  onRange: (r: string) => void;
  /**
   * Switch to another outcome of the same question. The label comes along so
   * the caller can register the new contract as an event market — without it
   * the page has no idea what class the ticker is and falls back to drawing a
   * stock terminal around it.
   */
  onPick: (ticker: string, label: string) => void;
}) {
  const [market, setMarket] = useState<EventMarket | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const abort = new AbortController();
    setMarket(null);
    setFailed(false);
    api
      .eventMarket(ticker, abort.signal)
      .then((m) => { if (!abort.signal.aborted) setMarket(m); })
      .catch(() => { if (!abort.signal.aborted) setFailed(true); });
    return () => abort.abort();
  }, [ticker]);

  const live = market?.last ?? (bars.length > 0 ? bars[bars.length - 1]!.c : 0);
  const opened = bars.length > 0 ? bars[0]!.c : live;
  const move = live - opened;

  return (
    <div style={{ padding: "16px 18px 40px", maxWidth: 1000 }}>
      {/* the question, which is the whole point */}
      <div style={{ display: "flex", alignItems: "baseline", gap: 10, flexWrap: "wrap" }}>
        {market?.category && (
          <span
            className="label"
            style={{
              fontSize: 9.5,
              letterSpacing: "0.1em",
              color: "var(--amber)",
              border: "1px solid var(--amber-dim)",
              borderRadius: 3,
              padding: "2px 6px",
            }}
          >
            {market.category}
          </span>
        )}
        <span className="mono" style={{ fontSize: 10.5, color: "var(--ink-faint)" }}>
          {ticker}
        </span>
        <span style={{ flex: 1 }} />
        {market?.closes_at && (
          <span style={{ fontSize: 11.5, color: "var(--ink-faint)" }}>
            closes {new Date(market.closes_at / 1e6).toLocaleDateString(undefined, {
              day: "numeric", month: "short", year: "numeric",
            })}
          </span>
        )}
      </div>

      <h1
        className="serif"
        style={{ fontSize: 26, lineHeight: 1.2, margin: "8px 0 0", maxWidth: "34ch" }}
      >
        {market?.event_title || market?.question || ticker}
      </h1>

      {/* the outcome, and what the market thinks of it */}
      <div
        style={{
          display: "flex",
          alignItems: "flex-end",
          gap: 22,
          margin: "18px 0 0",
          flexWrap: "wrap",
        }}
      >
        <div>
          <div style={{ fontSize: 13.5, color: "var(--ink-muted)", marginBottom: 2 }}>
            {market?.outcome ?? " "}
          </div>
          <div style={{ display: "flex", alignItems: "baseline", gap: 10 }}>
            <span className="num" style={{ fontSize: 40, lineHeight: 1, color: "var(--ink)" }}>
              {probability(live)}
            </span>
            <span
              className="num"
              style={{ fontSize: 14, color: move >= 0 ? "var(--green)" : "var(--red)" }}
            >
              {move >= 0 ? "+" : "−"}
              {probability(Math.abs(move))}
            </span>
          </div>
        </div>

        {market && (
          <>
            {/* Yes and No, priced in cents, which is how you buy one. */}
            <div style={{ display: "flex", gap: 8 }}>
              <Side label="Yes" price={market.yes_ask} tone="green" />
              <Side label="No" price={1 - market.yes_bid} tone="red" />
            </div>
            <div style={{ display: "flex", gap: 20, fontSize: 11.5, color: "var(--ink-dim)" }}>
              <Stat label="volume" value={compact(market.volume)} />
              <Stat label="24h" value={compact(market.volume_24h)} />
              <Stat label="open interest" value={compact(market.open_interest)} />
            </div>
          </>
        )}
      </div>

      {failed && (
        <div style={{ marginTop: 14, fontSize: 12.5, color: "var(--ink-faint)" }}>
          Could not load the rest of this question — the chart below is still live.
        </div>
      )}

      {/* the probability over time */}
      <div style={{ marginTop: 22 }}>
        <RangeBar
          range={range}
          interval={interval}
          available={candles?.available ?? []}
          openedAt={candles?.opened_at}
          onRange={onRange}
          onInterval={onInterval}
        />
        {barsError && (
          <div style={{ margin: "10px 0", fontSize: 12.5, color: "var(--red)" }}>{barsError}</div>
        )}
        <CandleChart
          bars={bars}
          loading={loadingBars}
          height={330}
          assetClass="event"
          emptyMessage="No history for this window."
        />
      </div>

      {market?.siblings && market.siblings.length > 0 && (
        <Outcomes
          title={market.question}
          outcomes={market.siblings}
          current={{ ticker, outcome: market.outcome, last: live }}
          onPick={onPick}
        />
      )}

      {market?.rules && <Rules text={market.rules} />}
    </div>
  );
}

function Side({ label, price, tone }: { label: string; price: number; tone: "green" | "red" }) {
  return (
    <div
      style={{
        minWidth: 78,
        padding: "8px 12px",
        borderRadius: 7,
        border: `1px solid var(--${tone}-dim)`,
        background: `var(--${tone}-wash)`,
      }}
    >
      <div className="label" style={{ fontSize: 9.5, color: "var(--ink-dim)" }}>
        {label}
      </div>
      <div className="num" style={{ fontSize: 17, color: `var(--${tone})` }}>
        {cents(price)}
      </div>
    </div>
  );
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <div className="label" style={{ fontSize: 9, color: "var(--ink-faint)" }}>
        {label}
      </div>
      <div className="num" style={{ fontSize: 13, color: "var(--ink-muted)" }}>
        {value}
      </div>
    </div>
  );
}

/**
 * The other answers to the same question.
 *
 * Sorted by probability, because that is the order somebody reads a field of
 * runners in, and each is a link — the natural next click on "Vance at 21%" is
 * "well, who else?".
 */
function Outcomes({
  title,
  outcomes,
  current,
  onPick,
}: {
  title: string;
  outcomes: { ticker: string; outcome: string; last: number }[];
  current: { ticker: string; outcome: string; last: number };
  onPick: (ticker: string, label: string) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const all = [current, ...outcomes].sort((a, b) => b.last - a.last);
  const shown = expanded ? all : all.slice(0, 8);

  return (
    <section style={{ marginTop: 30 }}>
      <h2 className="serif" style={{ fontSize: 17, margin: "0 0 3px" }}>
        Every outcome
      </h2>
      <p style={{ margin: "0 0 12px", fontSize: 12.5, color: "var(--ink-faint)" }}>{title}</p>

      <div style={{ display: "flex", flexDirection: "column", gap: 1 }}>
        {shown.map((o) => {
          const active = o.ticker === current.ticker;
          return (
            <button
              key={o.ticker}
              onClick={() => !active && onPick(o.ticker, o.outcome)}
              style={{
                display: "grid",
                gridTemplateColumns: "minmax(0,1fr) 54px",
                alignItems: "center",
                gap: 12,
                padding: "8px 11px",
                borderRadius: 5,
                textAlign: "left",
                background: active ? "var(--ground-float)" : "var(--ground-raised)",
                border: `1px solid ${active ? "var(--amber-dim)" : "transparent"}`,
                cursor: active ? "default" : "pointer",
              }}
            >
              <div style={{ minWidth: 0 }}>
                <div
                  style={{
                    fontSize: 13,
                    color: active ? "var(--amber-bright)" : "var(--ink)",
                    whiteSpace: "nowrap",
                    overflow: "hidden",
                    textOverflow: "ellipsis",
                  }}
                >
                  {o.outcome}
                </div>
                {/* The bar is the probability. Reading a field of thirty
                    numbers is slow; reading thirty bar lengths is not. */}
                <div
                  style={{
                    marginTop: 4,
                    height: 3,
                    borderRadius: 2,
                    background: "var(--ground-inset)",
                    overflow: "hidden",
                  }}
                >
                  <div
                    style={{
                      width: `${Math.max(1, Math.min(100, o.last * 100))}%`,
                      height: "100%",
                      background: active ? "var(--amber)" : "var(--ink-faint)",
                    }}
                  />
                </div>
              </div>
              <span
                className="num"
                style={{
                  fontSize: 13.5,
                  textAlign: "right",
                  color: active ? "var(--amber-bright)" : "var(--ink-muted)",
                }}
              >
                {probability(o.last)}
              </span>
            </button>
          );
        })}
      </div>

      {all.length > 8 && (
        <button
          onClick={() => setExpanded((v) => !v)}
          className="label"
          style={{ marginTop: 9, fontSize: 11, color: "var(--ink-dim)" }}
        >
          {expanded ? "show fewer" : `show all ${all.length}`}
        </button>
      )}
    </section>
  );
}

/** How it resolves — the sentence that decides who was right. */
function Rules({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  return (
    <section style={{ marginTop: 26 }}>
      <button
        onClick={() => setOpen((v) => !v)}
        style={{ fontSize: 12.5, color: "var(--ink-dim)", display: "flex", gap: 7 }}
      >
        <span style={{ color: "var(--amber)" }}>{open ? "−" : "+"}</span>
        How this resolves
      </button>
      {open && (
        <p
          style={{
            margin: "9px 0 0",
            fontSize: 12.5,
            lineHeight: 1.7,
            color: "var(--ink-muted)",
            maxWidth: "70ch",
            paddingLeft: 18,
            borderLeft: "1px solid var(--rule-soft)",
          }}
        >
          {text}
        </p>
      )}
    </section>
  );
}

/**
 * Kalshi-style range buttons.
 *
 * Ranges only. The bar width is a consequence of the range here, not a separate
 * decision somebody should have to make: nobody choosing "all" on a two-year
 * question also wants to specify minutes. The server picks the finest width
 * that covers the span and says which it used.
 */
const EVENT_RANGES: { key: string; label: string; days: number }[] = [
  { key: "1d", label: "1D", days: 1 },
  { key: "5d", label: "1W", days: 5 },
  { key: "1mo", label: "1M", days: 30 },
  { key: "6mo", label: "6M", days: 180 },
  { key: "1y", label: "1Y", days: 365 },
  { key: "all", label: "ALL", days: Number.MAX_SAFE_INTEGER },
];

function RangeBar({
  range,
  interval,
  available,
  openedAt,
  onRange,
  onInterval,
}: {
  range: string;
  interval: CandleInterval;
  available: Reach[];
  openedAt?: number;
  onRange: (r: string) => void;
  onInterval: (i: CandleInterval) => void;
}) {
  const ageDays = openedAt ? (Date.now() - openedAt / 1e6) / 86_400_000 : null;

  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 4,
        paddingBottom: 10,
        flexWrap: "wrap",
      }}
    >
      {EVENT_RANGES.map(({ key, label, days }) => {
        // A range longer than the contract has existed shows the same thing as
        // ALL. Offering it as a distinct choice is a button that lies.
        const beyond = ageDays !== null && days > ageDays && key !== "all";
        const active = range === key;
        return (
          <button
            key={key}
            onClick={() => onRange(key)}
            title={beyond ? "Longer than this contract has existed" : undefined}
            style={{
              fontFamily: "var(--mono)",
              fontSize: 11,
              padding: "4px 11px",
              borderRadius: 4,
              color: active ? "var(--ground)" : "var(--ink-dim)",
              background: active ? "var(--amber)" : "transparent",
              border: "1px solid transparent",
              opacity: beyond ? 0.4 : 1,
            }}
          >
            {label}
          </button>
        );
      })}
      <span style={{ flex: 1 }} />
      {/* Which bar width the server actually used, as a fact rather than a
          control — the range is the decision. */}
      {available.length > 0 && (
        <button
          onClick={() => {
            const widths = available.map((a) => a.interval);
            const i = widths.indexOf(interval);
            onInterval(widths[(i + 1) % widths.length]!);
          }}
          className="mono"
          title="Bar width — click to change"
          style={{ fontSize: 10, color: "var(--ink-faint)", padding: "3px 7px" }}
        >
          {interval} bars
        </button>
      )}
    </div>
  );
}
