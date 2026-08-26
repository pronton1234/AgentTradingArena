import { useEffect, useState } from "react";
import { api } from "./api/client";
import { Backtests } from "./pages/Backtests";
import { BacktestResult } from "./pages/BacktestResult";
import { LiveArena } from "./pages/LiveArena";

type View = { name: "arena" } | { name: "backtests" } | { name: "result"; id: string };

/**
 * Routing is a state variable rather than a router.
 *
 * Three views and no deep-linking requirement yet; a router would be more
 * configuration than navigation. The hash is kept in sync so a reload lands
 * back where you were, which is the one thing you actually miss without one.
 */
export function App() {
  const [view, setView] = useState<View>(() => parseHash(window.location.hash));
  const [health, setHealth] = useState<{ version: string; live_session: string } | null>(null);
  const [now, setNow] = useState(() => new Date());

  useEffect(() => {
    const onHashChange = () => setView(parseHash(window.location.hash));
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, []);

  useEffect(() => {
    window.location.hash = toHash(view);
  }, [view]);

  useEffect(() => {
    const load = () => api.health().then(setHealth).catch(() => setHealth(null));
    load();
    const id = window.setInterval(load, 20_000);
    return () => window.clearInterval(id);
  }, []);

  useEffect(() => {
    const id = window.setInterval(() => setNow(new Date()), 1000);
    return () => window.clearInterval(id);
  }, []);

  return (
    <div style={{ display: "flex", flexDirection: "column", height: "100%", minHeight: 0 }}>
      <header
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          padding: "16px 26px",
          borderBottom: "1px solid var(--rule)",
          flexShrink: 0,
        }}
      >
        <div style={{ display: "flex", alignItems: "baseline", gap: 22 }}>
          <div className="serif" style={{ fontSize: 25 }}>
            Agent Trading Arena
          </div>
          <nav style={{ display: "flex", gap: 4 }}>
            <NavButton active={view.name === "arena"} onClick={() => setView({ name: "arena" })}>
              Live
            </NavButton>
            <NavButton
              active={view.name === "backtests" || view.name === "result"}
              onClick={() => setView({ name: "backtests" })}
            >
              Backtests
            </NavButton>
          </nav>
        </div>

        <div style={{ display: "flex", alignItems: "center", gap: 22 }}>
          {health?.live_session ? (
            <div style={{ display: "flex", alignItems: "center", gap: 7 }}>
              <div
                style={{
                  width: 7,
                  height: 7,
                  borderRadius: "50%",
                  background: "var(--green)",
                  boxShadow: "0 0 9px var(--green)",
                }}
              />
              <span className="num" style={{ fontSize: 11, color: "var(--green)" }}>
                {health.live_session}
              </span>
            </div>
          ) : (
            <span className="num" style={{ fontSize: 11, color: "var(--ink-faint)" }}>
              no live session
            </span>
          )}
          <span className="num" style={{ fontSize: 12, color: "var(--ink-dim)" }}>
            {now.toLocaleTimeString("en-US", { hour12: false })}
          </span>
        </div>
      </header>

      {view.name === "arena" && <LiveArena />}
      {view.name === "backtests" && <Backtests onOpen={(id) => setView({ name: "result", id })} />}
      {view.name === "result" && (
        <BacktestResult id={view.id} onBack={() => setView({ name: "backtests" })} />
      )}
    </div>
  );
}

function NavButton({
  active,
  onClick,
  children,
}: {
  active: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      onClick={onClick}
      style={{
        fontSize: 12,
        letterSpacing: "0.06em",
        textTransform: "uppercase",
        padding: "6px 12px",
        color: active ? "var(--ink)" : "var(--ink-faint)",
        borderBottom: `2px solid ${active ? "var(--amber)" : "transparent"}`,
      }}
    >
      {children}
    </button>
  );
}

function parseHash(hash: string): View {
  const clean = hash.replace(/^#\/?/, "");
  if (clean.startsWith("backtests/")) {
    const id = clean.slice("backtests/".length);
    if (id) return { name: "result", id };
  }
  if (clean === "backtests") return { name: "backtests" };
  return { name: "arena" };
}

function toHash(view: View): string {
  switch (view.name) {
    case "arena":
      return "#/";
    case "backtests":
      return "#/backtests";
    case "result":
      return `#/backtests/${view.id}`;
  }
}
