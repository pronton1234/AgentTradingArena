/**
 * Finding something to trade.
 *
 * One box over every venue: 500-odd Coinbase pairs, every listed stock and
 * ETF, and Kalshi's open contracts. Somebody typing "doge" or "tesla" or
 * "election" should not have to choose a market first — that is a fact about
 * our architecture, not about what they want.
 *
 * Opens with the keyboard (⌘K or /) because anyone who uses a terminal expects
 * that, and closes on Escape because a search box you cannot escape is a trap.
 */

import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { Match } from "../api/types";

/** How long to wait after a keystroke before asking the server. */
const DEBOUNCE_MS = 180;

export function InstrumentSearch({
  open,
  onClose,
  onPick,
}: {
  open: boolean;
  onClose: () => void;
  onPick: (match: Match) => void;
}) {
  const [term, setTerm] = useState("");
  const [matches, setMatches] = useState<Match[]>([]);
  const [busy, setBusy] = useState(false);
  const [highlight, setHighlight] = useState(0);
  const input = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open) {
      setTerm("");
      setMatches([]);
      setHighlight(0);
      // A frame's delay: the input does not exist until this render commits.
      requestAnimationFrame(() => input.current?.focus());
    }
  }, [open]);

  // Debounced, and every in-flight request is abandoned when a newer one
  // starts — otherwise a slow early query can land after a fast later one and
  // overwrite it with stale results.
  useEffect(() => {
    if (!open || term.trim().length < 1) {
      setMatches([]);
      return;
    }
    const abort = new AbortController();
    const timer = window.setTimeout(() => {
      setBusy(true);
      api.searchInstruments(term.trim(), abort.signal)
        .then((r) => { if (!abort.signal.aborted) { setMatches(r.matches ?? []); setHighlight(0); } })
        .catch(() => { if (!abort.signal.aborted) setMatches([]); })
        .finally(() => { if (!abort.signal.aborted) setBusy(false); });
    }, DEBOUNCE_MS);

    return () => { window.clearTimeout(timer); abort.abort(); };
  }, [term, open]);

  const choose = useCallback((m: Match) => { onPick(m); onClose(); }, [onPick, onClose]);

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "Escape") { onClose(); return; }
    if (e.key === "ArrowDown") { e.preventDefault(); setHighlight((h) => Math.min(h + 1, matches.length - 1)); }
    if (e.key === "ArrowUp") { e.preventDefault(); setHighlight((h) => Math.max(h - 1, 0)); }
    if (e.key === "Enter" && matches[highlight]) { e.preventDefault(); choose(matches[highlight]!); }
  };

  if (!open) return null;

  return (
    <div
      onClick={onClose}
      role="dialog"
      aria-modal="true"
      aria-label="Search markets"
      style={{
        position: "fixed",
        inset: 0,
        background: "rgba(0,0,0,0.55)",
        display: "flex",
        justifyContent: "center",
        paddingTop: "12vh",
        zIndex: 60,
      }}
    >
      <div
        onClick={(e) => e.stopPropagation()}
        onKeyDown={onKeyDown}
        style={{
          width: "min(560px, calc(100% - 32px))",
          height: "fit-content",
          maxHeight: "70vh",
          background: "var(--ground-float)",
          border: "1px solid var(--rule)",
          borderRadius: 8,
          overflow: "hidden",
          boxShadow: "0 24px 70px rgba(0,0,0,0.6)",
          display: "flex",
          flexDirection: "column",
        }}
      >
        <input
          ref={input}
          value={term}
          onChange={(e) => setTerm(e.target.value)}
          placeholder="Search any market — bitcoin, TSLA, doge, election…"
          spellCheck={false}
          style={{
            border: "none",
            borderBottom: "1px solid var(--rule-soft)",
            background: "transparent",
            padding: "14px 16px",
            color: "var(--ink)",
            font: "inherit",
            fontSize: 15,
            outline: "none",
          }}
        />

        <div style={{ overflow: "auto" }}>
          {matches.length === 0 ? (
            <Empty term={term} busy={busy} />
          ) : (
            matches.map((m, i) => (
              <Row
                key={`${m.class}:${m.symbol}`}
                match={m}
                active={i === highlight}
                onHover={() => setHighlight(i)}
                onClick={() => choose(m)}
              />
            ))
          )}
        </div>

        <div
          style={{
            display: "flex",
            gap: 14,
            padding: "7px 14px",
            borderTop: "1px solid var(--rule-soft)",
            fontSize: 10.5,
            color: "var(--ink-faint)",
          }}
        >
          <span>↑↓ move</span>
          <span>↵ open</span>
          <span>esc close</span>
        </div>
      </div>
    </div>
  );
}

function Row({
  match, active, onHover, onClick,
}: {
  match: Match;
  active: boolean;
  onHover: () => void;
  onClick: () => void;
}) {
  return (
    <button
      onClick={onClick}
      onMouseEnter={onHover}
      style={{
        display: "flex",
        alignItems: "center",
        gap: 12,
        width: "100%",
        padding: "9px 16px",
        textAlign: "left",
        background: active ? "var(--ground-inset)" : "transparent",
      }}
    >
      <span
        className="num"
        style={{ color: "var(--ink)", fontSize: 12.5, minWidth: 108, flexShrink: 0 }}
      >
        {match.symbol}
      </span>
      <span
        style={{
          flex: 1,
          minWidth: 0,
          fontSize: 12,
          color: "var(--ink-dim)",
          overflow: "hidden",
          textOverflow: "ellipsis",
          whiteSpace: "nowrap",
        }}
      >
        {match.name}
      </span>
      <Badge kind={match.class} />
      {!match.chartable && (
        <span
          title="Prediction markets have no bar history to chart"
          style={{ fontSize: 9.5, color: "var(--ink-faint)" }}
        >
          no chart
        </span>
      )}
    </button>
  );
}

function Badge({ kind }: { kind: string }) {
  const colour =
    kind === "crypto" ? "var(--amber)" : kind === "equity" ? "var(--blue)" : "var(--violet)";
  const label = kind === "equity" ? "stock" : kind === "event" ? "event" : "crypto";
  return (
    <span
      className="label"
      style={{
        fontSize: 9,
        color: colour,
        border: `1px solid ${colour}`,
        borderRadius: 3,
        padding: "1px 5px",
        opacity: 0.85,
        flexShrink: 0,
      }}
    >
      {label}
    </span>
  );
}

function Empty({ term, busy }: { term: string; busy: boolean }) {
  return (
    <div style={{ padding: "26px 16px", textAlign: "center", color: "var(--ink-faint)", fontSize: 12.5 }}>
      {busy
        ? "Searching…"
        : term.trim()
          ? `Nothing matching "${term.trim()}".`
          : "Every Coinbase pair, every listed stock, and Kalshi's open contracts."}
    </div>
  );
}

/** ⌘K, Ctrl-K, or / anywhere that is not already a text field. */
export function useSearchHotkey(onOpen: () => void) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const typing =
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.isContentEditable);

      if ((e.key === "k" && (e.metaKey || e.ctrlKey)) || (e.key === "/" && !typing)) {
        e.preventDefault();
        onOpen();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onOpen]);
}
