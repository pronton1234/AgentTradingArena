import { Suspense, lazy, useCallback, useEffect, useState } from "react";
import { SignIn } from "./components/SignIn";
import { Backtests } from "./pages/Backtests";
import { Docs } from "./pages/Docs";
import { DEFAULT_SLUG } from "./docs/nav";
import { Ladder } from "./pages/Ladder";
import { BacktestResult } from "./pages/BacktestResult";
import { Landing } from "./pages/Landing";
import { Pricing } from "./pages/Pricing";
import { LiveRuns } from "./pages/LiveRuns";
import { Settings } from "./pages/Settings";
import { LiveArena } from "./pages/LiveArena";

const GITHUB_URL = "https://github.com/pronton1234/agent-trading-arena";

/**
 * The editor is loaded on demand.
 *
 * CodeMirror is most of the JavaScript on this site, and only one page uses it.
 * A visitor reading the landing page or watching the arena should not download
 * a Python editor to do it.
 */
const Author = lazy(() => import("./pages/Author").then((m) => ({ default: m.Author })));

/** The replay carries its own chart and scrubbing machinery. */
const Duel = lazy(() => import("./pages/Duel").then((m) => ({ default: m.Duel })));

type View =
  | { name: "home" }
  | { name: "arena" }
  | { name: "build" }
  | { name: "ladder" }
  | { name: "docs"; page: string }
  | { name: "duel"; id: string }
  | { name: "backtests" }
  | { name: "pricing" }
  | { name: "liveruns" }
  | { name: "settings" }
  | { name: "result"; id: string };

interface Me {
  signed_in: boolean;
  user?: { id: number; handle: string; email: string };
}

/**
 * Routing is a state variable kept in sync with the hash.
 *
 * Eight views and no need for nested routes or loaders, so a router would be
 * more configuration than navigation. The hash keeps deep links and reloads
 * working, which is the one thing you actually miss without one.
 */
export function App() {
  const [view, setView] = useState<View>(() => parseHash(window.location.hash));
  const [me, setMe] = useState<Me>({ signed_in: false });
  const [showSignIn, setShowSignIn] = useState(false);
  const [banner, setBanner] = useState<string | null>(null);

  useEffect(() => {
    const onHashChange = () => setView(parseHash(window.location.hash));
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, []);

  useEffect(() => {
    window.location.hash = toHash(view);
  }, [view]);

  const refreshMe = useCallback(() => {
    fetch("/api/me")
      .then((r) => r.json())
      .then(setMe)
      .catch(() => setMe({ signed_in: false }));
  }, []);

  useEffect(refreshMe, [refreshMe]);

  // The sign-in callback redirects back with a marker; report the outcome once
  // and take it out of the URL so a reload does not repeat the message.
  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const signin = params.get("signin");
    const billing = params.get("billing");
    if (!signin && !billing) return;

    // Each outcome a callback can redirect with, said in a way that tells
    // somebody what to do next rather than what went wrong internally.
    const signinOutcomes: Record<string, string> = {
      ok: "You're signed in.",
      expired: "That sign-in link had expired or had already been used. Try again.",
      cancelled: "Sign-in was cancelled. Nothing happened.",
      failed: "Google could not confirm that account. Try again, or use an emailed link.",
      unavailable: "Signing in with Google is not set up on this deployment.",
    };
    // Stripe's own return. This says "thank you", not "you are on Pro": the
    // plan arrives by webhook a moment later, and claiming the upgrade before
    // it lands would occasionally be a lie.
    const billingOutcomes: Record<string, string> = {
      ok: "Thanks — your plan is being activated. It should show up within a few seconds.",
      cancelled: "Checkout was cancelled. Nothing was charged.",
    };

    if (signin) setBanner(signinOutcomes[signin] ?? signinOutcomes.expired!);
    else if (billing) setBanner(billingOutcomes[billing] ?? billingOutcomes.ok!);

    if (signin === "ok" || billing === "ok") refreshMe();
    window.history.replaceState({}, "", window.location.pathname + window.location.hash);
    const timer = window.setTimeout(() => setBanner(null), 6000);
    return () => window.clearTimeout(timer);
  }, [refreshMe]);

  const signOut = async () => {
    await fetch("/api/auth/signout", { method: "POST" });
    setMe({ signed_in: false });
  };

  return (
    <div style={{ display: "flex", flexDirection: "column", height: "100%", minHeight: 0 }}>
      <header
        className="app-header"
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          padding: "14px 26px",
          borderBottom: "1px solid var(--rule)",
          flexShrink: 0,
          gap: 16,
        }}
      >
        <div
          className="app-brand"
          style={{ display: "flex", alignItems: "baseline", gap: 22, minWidth: 0 }}
        >
          <button
            onClick={() => setView({ name: "home" })}
            className="serif"
            style={{ fontSize: 22, whiteSpace: "nowrap" }}
          >
            Agent Trading Arena
          </button>
          <nav style={{ display: "flex", gap: 2 }}>
            <NavButton active={view.name === "arena"} onClick={() => setView({ name: "arena" })}>
              Live
            </NavButton>
            <NavButton active={view.name === "build"} onClick={() => setView({ name: "build" })}>
              Build
            </NavButton>
            <NavButton
              active={view.name === "ladder" || view.name === "duel"}
              onClick={() => setView({ name: "ladder" })}
            >
              Ladder
            </NavButton>
            <NavButton
              active={view.name === "docs"}
              onClick={() => setView({ name: "docs", page: DEFAULT_SLUG })}
            >
              Docs
            </NavButton>
            <NavButton
              active={view.name === "backtests" || view.name === "result"}
              onClick={() => setView({ name: "backtests" })}
            >
              Backtest
            </NavButton>
            <NavButton
              active={view.name === "liveruns"}
              onClick={() => setView({ name: "liveruns" })}
            >
              My agents
            </NavButton>
            <NavButton active={view.name === "pricing"} onClick={() => setView({ name: "pricing" })}>
              Plans
            </NavButton>
          </nav>
        </div>

        <div style={{ display: "flex", alignItems: "center", gap: 14 }}>
          {me.signed_in ? (
            <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
              <button
                onClick={() => setView({ name: "settings" })}
                className="num"
                title="Settings"
                style={{
                  fontSize: 12,
                  color: view.name === "settings" ? "var(--amber)" : "var(--ink-dim)",
                }}
              >
                {me.user?.handle}
              </button>
              <button onClick={signOut} className="label" style={{ color: "var(--ink-faint)" }}>
                sign out
              </button>
            </div>
          ) : (
            <button
              onClick={() => setShowSignIn(true)}
              style={{ fontSize: 12.5, color: "var(--amber)" }}
            >
              Sign in
            </button>
          )}

          <a
            href={GITHUB_URL}
            target="_blank"
            rel="noreferrer noopener"
            aria-label="Source on GitHub"
            title="Source on GitHub"
            style={{ display: "flex", color: "var(--ink-dim)", borderBottom: "none" }}
          >
            <GitHubMark />
          </a>
        </div>
      </header>

      {banner && (
        <div
          role="status"
          style={{
            padding: "9px 26px",
            background: "var(--ground-raised)",
            borderBottom: "1px solid var(--rule)",
            fontSize: 12.5,
            color: "var(--ink-muted)",
          }}
        >
          {banner}
        </div>
      )}

      {view.name === "home" && (
        <Landing
          onWatchLive={() => setView({ name: "arena" })}
          onBacktest={() => setView({ name: "backtests" })}
          onBuildAgent={() => setView({ name: "build" })}
        />
      )}
      {view.name === "arena" && <LiveArena />}
      {view.name === "pricing" && (
        <Pricing signedIn={me.signed_in} onSignIn={() => setShowSignIn(true)} />
      )}
      {view.name === "settings" && (
        <Settings signedIn={me.signed_in} onSignIn={() => setShowSignIn(true)} />
      )}
      {view.name === "liveruns" && (
        <LiveRuns
          signedIn={me.signed_in}
          onSignIn={() => setShowSignIn(true)}
          onSeePlans={() => setView({ name: "pricing" })}
          onBuildAgent={() => setView({ name: "build" })}
        />
      )}
      {view.name === "docs" && (
        <Docs
          slug={view.page}
          onNavigate={(page) => setView({ name: "docs", page })}
          onBuildAgent={() => setView({ name: "build" })}
          onBacktest={() => setView({ name: "backtests" })}
        />
      )}
      {view.name === "ladder" && (
        <Ladder
          signedIn={me.signed_in}
          onSignIn={() => setShowSignIn(true)}
          onOpenDuel={(id) => setView({ name: "duel", id })}
          onBuildAgent={() => setView({ name: "build" })}
        />
      )}
      {view.name === "duel" && (
        <Suspense fallback={<Loading>Loading the recording…</Loading>}>
          <Duel id={view.id} onBack={() => setView({ name: "ladder" })} />
        </Suspense>
      )}
      {view.name === "build" && (
        <Suspense fallback={<Loading>Opening the editor…</Loading>}>
          <Author
          signedIn={me.signed_in}
          onSignIn={() => setShowSignIn(true)}
          onSeePlans={() => setView({ name: "pricing" })}
        />
        </Suspense>
      )}
      {view.name === "backtests" && (
        <Backtests
          onOpen={(id) => setView({ name: "result", id })}
          signedIn={me.signed_in}
          onSignIn={() => setShowSignIn(true)}
          onBuildAgent={() => setView({ name: "build" })}
          onSeePlans={() => setView({ name: "pricing" })}
        />
      )}
      {view.name === "result" && (
        <BacktestResult id={view.id} onBack={() => setView({ name: "backtests" })} />
      )}

      {showSignIn && (
        <SignIn
          onClose={() => setShowSignIn(false)}
          onSignedIn={() => {
            setShowSignIn(false);
            refreshMe();
          }}
        />
      )}
    </div>
  );
}

function Loading({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        flex: 1,
        display: "grid",
        placeItems: "center",
        color: "var(--ink-faint)",
        fontSize: 13,
      }}
    >
      {children}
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

function GitHubMark() {
  return (
    <svg width="19" height="19" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
      <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82a7.4 7.4 0 0 1 2-.27c.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z" />
    </svg>
  );
}

function parseHash(hash: string): View {
  const clean = hash.replace(/^#\/?/, "");
  if (clean.startsWith("backtests/")) {
    const id = clean.slice("backtests/".length);
    if (id) return { name: "result", id };
  }
  if (clean === "backtests") return { name: "backtests" };
  if (clean === "pricing" || clean === "plans") return { name: "pricing" };
  if (clean === "my-agents" || clean === "liveruns") return { name: "liveruns" };
  if (clean === "settings") return { name: "settings" };
  if (clean === "build") return { name: "build" };
  if (clean === "ladder") return { name: "ladder" };
  if (clean.startsWith("docs/")) {
    const page = clean.slice("docs/".length);
    if (page) return { name: "docs", page };
  }
  if (clean === "docs") return { name: "docs", page: DEFAULT_SLUG };
  if (clean.startsWith("duels/")) {
    const id = clean.slice("duels/".length);
    if (id) return { name: "duel", id };
  }
  if (clean === "live" || clean === "arena") return { name: "arena" };
  return { name: "home" };
}

function toHash(view: View): string {
  switch (view.name) {
    case "home":
      return "#/";
    case "arena":
      return "#/live";
    case "build":
      return "#/build";
    case "ladder":
      return "#/ladder";
    case "docs":
      return `#/docs/${view.page}`;
    case "duel":
      return `#/duels/${view.id}`;
    case "backtests":
      return "#/backtests";
    case "pricing":
      return "#/pricing";
    case "liveruns":
      return "#/my-agents";
    case "settings":
      return "#/settings";
    case "result":
      return `#/backtests/${view.id}`;
  }
}
