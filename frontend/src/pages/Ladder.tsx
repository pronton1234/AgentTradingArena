/**
 * The ladder.
 *
 * One board per market, because an agent tuned to crypto volatility is not
 * thereby good at equities. Each row carries a word as well as a number —
 * "1240" means nothing to someone who has never seen a chess rating, and
 * "Competent" means something immediately.
 *
 * The board is public. It is the most interesting page here, and asking for an
 * account before letting anyone look at it would be a strange trade.
 */

import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { percent } from "../lib/format";
import type { Duel, LadderEntry, Market, SavedAgent } from "../api/types";

const MARKETS: { key: Market; label: string; note: string }[] = [
  { key: "crypto", label: "Crypto", note: "BTC-USD, daily bars" },
  { key: "equity", label: "Stocks", note: "AAPL, daily bars" },
];

export function Ladder({
  signedIn,
  onSignIn,
  onOpenDuel,
  onBuildAgent,
}: {
  signedIn: boolean;
  onSignIn: () => void;
  onOpenDuel: (id: string) => void;
  onBuildAgent: () => void;
}) {
  const [market, setMarket] = useState<Market>("crypto");
  const [entries, setEntries] = useState<LadderEntry[]>([]);
  const [recent, setRecent] = useState<Duel[]>([]);
  const [mine, setMine] = useState<SavedAgent[]>([]);
  const [status, setStatus] = useState<string | null>(null);
  const [fighting, setFighting] = useState(false);

  const refresh = useCallback(() => {
    api
      .ladder(market)
      .then((r) => setEntries(r.entries))
      .catch(() => setEntries([]));
    api.duels().then(setRecent).catch(() => setRecent([]));
  }, [market]);

  useEffect(refresh, [refresh]);

  useEffect(() => {
    if (!signedIn) {
      setMine([]);
      return;
    }
    api.myAgents().then(setMine).catch(() => setMine([]));
  }, [signedIn]);

  const challenge = async (opponent: LadderEntry | null, autoPair: boolean) => {
    if (!signedIn) {
      onSignIn();
      return;
    }
    const challenger = mine[0];
    if (!challenger) {
      setStatus("Build an agent first — you need one to send into a duel.");
      return;
    }
    setFighting(true);
    setStatus(null);
    try {
      const fought = await api.challenge({
        challenger_id: challenger.id,
        opponent_id: opponent?.agent_id,
        market,
        // On by default: sharing a book is the more interesting game, and a
        // market maker's whole edge is being on the other side of somebody.
        interference: true,
        auto_pair: autoPair,
      });
      refresh();
      onOpenDuel(fought.duel.id);
    } catch (e) {
      setStatus(e instanceof Error ? e.message : String(e));
    } finally {
      setFighting(false);
    }
  };

  return (
    <div style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      <div style={{ maxWidth: 1080, margin: "0 auto", padding: "28px 26px 60px" }}>
        <header style={{ marginBottom: 20 }}>
          <h1 className="serif" style={{ fontSize: 32, margin: "0 0 8px", lineHeight: 1.15 }}>
            The ladder
          </h1>
          <p style={{ margin: 0, color: "var(--ink-dim)", fontSize: 14, maxWidth: 620 }}>
            Two agents trade the same random year of history. Whoever ends with more money wins, and
            the rating moves further when the result was surprising.
          </p>
        </header>

        <div style={{ display: "flex", gap: 2, marginBottom: 16, flexWrap: "wrap" }}>
          {MARKETS.map((m) => (
            <button
              key={m.key}
              onClick={() => setMarket(m.key)}
              style={{
                fontSize: 12,
                letterSpacing: "0.06em",
                textTransform: "uppercase",
                padding: "6px 13px",
                color: market === m.key ? "var(--ink)" : "var(--ink-faint)",
                borderBottom: `2px solid ${market === m.key ? "var(--amber)" : "transparent"}`,
              }}
            >
              {m.label}
            </button>
          ))}
          <span style={{ alignSelf: "center", marginLeft: 10, fontSize: 11.5, color: "var(--ink-faint)" }}>
            {MARKETS.find((m) => m.key === market)?.note}
          </span>
        </div>

        {status && (
          <div
            role="status"
            style={{
              marginBottom: 14,
              padding: "10px 13px",
              borderRadius: 5,
              fontSize: 12.5,
              background: "var(--red-wash)",
              color: "var(--red)",
            }}
          >
            {status}
          </div>
        )}

        <div style={{ display: "flex", gap: 10, marginBottom: 18, flexWrap: "wrap" }}>
          <button
            onClick={() => challenge(null, true)}
            disabled={fighting}
            style={{
              background: "var(--amber)",
              color: "var(--ground)",
              border: "none",
              borderRadius: 5,
              padding: "9px 18px",
              fontSize: 13,
              fontWeight: 500,
            }}
          >
            {fighting ? "Fighting…" : "Find me a match"}
          </button>
          {!signedIn && (
            <span style={{ alignSelf: "center", fontSize: 12, color: "var(--ink-faint)" }}>
              Sign in to enter an agent.
            </span>
          )}
          {signedIn && mine.length === 0 && (
            <button onClick={onBuildAgent} style={{ fontSize: 12.5, color: "var(--amber)", alignSelf: "center" }}>
              Build an agent first →
            </button>
          )}
        </div>

        {entries.length === 0 ? (
          <Empty market={market} />
        ) : (
          <Board entries={entries} onChallenge={(e) => challenge(e, false)} busy={fighting} />
        )}

        {recent.length > 0 && <RecentDuels duels={recent} onOpen={onOpenDuel} />}
      </div>
    </div>
  );
}

function Board({
  entries,
  onChallenge,
  busy,
}: {
  entries: LadderEntry[];
  onChallenge: (e: LadderEntry) => void;
  busy: boolean;
}) {
  return (
    <div style={{ overflowX: "auto" }}>
      <table style={{ width: "100%", borderCollapse: "collapse", fontSize: 13, minWidth: 560 }}>
        <thead>
          <tr style={{ borderBottom: "1px solid var(--rule)" }}>
            {["", "Agent", "Rating", "", "W–L–D", ""].map((h, i) => (
              <th
                key={i}
                className="label"
                style={{
                  textAlign: i === 2 || i === 4 ? "right" : "left",
                  padding: "7px 10px",
                  color: "var(--ink-label)",
                  fontWeight: 400,
                }}
              >
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {entries.map((e) => (
            <tr key={e.agent_id} style={{ borderBottom: "1px solid var(--rule-faint)" }}>
              <td className="num" style={{ padding: "9px 10px", color: "var(--ink-faint)", width: 34 }}>
                {e.rank}
              </td>
              <td style={{ padding: "9px 10px", minWidth: 0 }}>
                <div style={{ color: "var(--ink)" }}>{e.agent_name}</div>
                {e.owner_label && (
                  <div style={{ fontSize: 11, color: "var(--ink-faint)" }}>{e.owner_label}</div>
                )}
              </td>
              <td className="num" style={{ padding: "9px 10px", textAlign: "right", color: "var(--ink)" }}>
                {Math.round(e.rating)}
              </td>
              <td style={{ padding: "9px 10px", fontSize: 11.5, color: "var(--ink-dim)" }}>
                {e.tier}
                {e.fixed && (
                  <span
                    title="A reference agent. Its rating is pegged so the ladder has a fixed yardstick."
                    style={{ marginLeft: 6, color: "var(--ink-faint)" }}
                  >
                    · benchmark
                  </span>
                )}
              </td>
              <td className="num" style={{ padding: "9px 10px", textAlign: "right", color: "var(--ink-dim)" }}>
                {e.wins}–{e.losses}–{e.draws}
              </td>
              <td style={{ padding: "9px 10px", textAlign: "right" }}>
                <button
                  onClick={() => onChallenge(e)}
                  disabled={busy}
                  style={{ fontSize: 11.5, color: "var(--amber)", whiteSpace: "nowrap" }}
                >
                  challenge
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function RecentDuels({ duels, onOpen }: { duels: Duel[]; onOpen: (id: string) => void }) {
  return (
    <div style={{ marginTop: 30 }}>
      <h2 className="label" style={{ color: "var(--ink-label)", margin: "0 0 10px" }}>
        Recent duels
      </h2>
      <div style={{ display: "flex", flexDirection: "column", gap: 1 }}>
        {duels.slice(0, 12).map((d) => (
          <button
            key={d.id}
            onClick={() => onOpen(d.id)}
            disabled={d.status !== "done"}
            style={{
              display: "flex",
              alignItems: "center",
              gap: 12,
              padding: "9px 13px",
              background: "var(--ground-raised)",
              fontSize: 12.5,
              textAlign: "left",
              flexWrap: "wrap",
            }}
          >
            <span className="label" style={{ color: "var(--ink-faint)", minWidth: 52 }}>
              {d.market}
            </span>
            <span style={{ flex: "1 1 120px", color: "var(--ink-muted)", minWidth: 0 }}>
              {d.status === "done" ? outcomeWords(d) : d.status === "failed" ? "could not be run" : d.status}
            </span>
            <span className="num" style={{ fontSize: 11, color: "var(--ink-faint)" }}>
              {new Date(d.created_at).toLocaleDateString()}
            </span>
          </button>
        ))}
      </div>
    </div>
  );
}

function outcomeWords(d: Duel): string {
  if (d.outcome === "draw") return "too close to call";
  const who = d.outcome === "challenger_wins" ? "challenger" : "opponent";
  return `${who} won by ${percent(Math.abs(d.margin), 1)}`;
}

function Empty({ market }: { market: Market }) {
  return (
    <div
      style={{
        padding: "34px 20px",
        textAlign: "center",
        border: "1px dashed var(--rule)",
        borderRadius: 6,
        color: "var(--ink-faint)",
        fontSize: 13,
        lineHeight: 1.6,
      }}
    >
      Nobody has fought a rated {market === "crypto" ? "crypto" : "stocks"} duel yet.
      <br />
      The first one starts the board.
    </div>
  );
}
