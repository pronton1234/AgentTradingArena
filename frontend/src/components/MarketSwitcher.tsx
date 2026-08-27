/**
 * Picking a market.
 *
 * Tabs with a name on them make you click to find out what happened. Each one
 * here carries a small chart and the move since the window opened, so the
 * choice is informed before you make it — and a market that has done something
 * interesting advertises itself.
 */

import { Sparkline } from "./Sparkline";
import { percent } from "../lib/format";
import type { InstrumentState } from "../api/types";

export interface MarketTab {
  symbol: string;
  label: string;
  class: string;
  /** Recent closes, for the sparkline. */
  history: number[];
  change: number;
  last: number;
  open: boolean;
}

export function MarketSwitcher({
  tabs,
  active,
  onSelect,
}: {
  tabs: MarketTab[];
  active: string;
  onSelect: (symbol: string) => void;
}) {
  return (
    <div
      role="tablist"
      aria-label="Markets"
      style={{
        display: "flex",
        gap: 1,
        overflowX: "auto",
        borderBottom: "1px solid var(--rule)",
        background: "var(--ground)",
      }}
    >
      {tabs.map((tab) => {
        const selected = tab.symbol === active;
        const up = tab.change >= 0;
        return (
          <button
            key={tab.symbol}
            role="tab"
            aria-selected={selected}
            onClick={() => onSelect(tab.symbol)}
            style={{
              display: "flex",
              alignItems: "center",
              gap: 10,
              padding: "9px 14px",
              minWidth: 172,
              flexShrink: 0,
              textAlign: "left",
              background: selected ? "var(--ground-raised)" : "transparent",
              borderBottom: `2px solid ${selected ? "var(--amber)" : "transparent"}`,
            }}
          >
            <div style={{ minWidth: 0, flex: 1 }}>
              <div
                className="num"
                style={{
                  fontSize: 11.5,
                  color: selected ? "var(--ink)" : "var(--ink-dim)",
                  whiteSpace: "nowrap",
                  overflow: "hidden",
                  textOverflow: "ellipsis",
                }}
              >
                {tab.label}
              </div>
              <div
                className="num"
                style={{ fontSize: 10.5, color: up ? "var(--green)" : "var(--red)", marginTop: 2 }}
              >
                {percent(tab.change, 2, true)}
                {!tab.open && (
                  <span style={{ color: "var(--ink-faint)", marginLeft: 6 }}>closed</span>
                )}
              </div>
            </div>
            {tab.history.length > 1 && (
              <Sparkline
                values={tab.history}
                width={46}
                height={22}
                color={up ? "var(--green)" : "var(--red)"}
              />
            )}
          </button>
        );
      })}
    </div>
  );
}

/** Build the tabs from an arena snapshot. */
export function tabsFrom(instruments: InstrumentState[], histories: Record<string, number[]>): MarketTab[] {
  return instruments.map((inst) => {
    const history = histories[inst.symbol] ?? [];
    const first = history[0];
    const last = history[history.length - 1] ?? inst.last ?? 0;
    return {
      symbol: inst.symbol,
      label: inst.symbol,
      class: inst.class,
      history,
      change: first && first > 0 ? last / first - 1 : 0,
      last,
      open: inst.is_open,
    };
  });
}
