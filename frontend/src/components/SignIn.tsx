/**
 * Sign-in, as a small panel rather than a page.
 *
 * There is no password to set and no account to confirm, so the whole flow is
 * one button or one field. Making that a full page with its own route would be
 * more ceremony than the interaction deserves.
 *
 * Which methods appear is asked of the server rather than assumed. A deployment
 * without Google credentials should not draw a Google button, because a button
 * that goes nowhere reads as the visitor's fault rather than ours.
 */

import { useEffect, useState } from "react";

interface Props {
  onClose: () => void;
  onSignedIn: () => void;
}

export function SignIn({ onClose }: Props) {
  const [email, setEmail] = useState("");
  const [state, setState] = useState<"idle" | "sending" | "sent" | "error">("idle");
  const [message, setMessage] = useState("");
  const [google, setGoogle] = useState(false);
  // Whether an emailed link would actually arrive, not whether the code exists.
  const [emailWorks, setEmailWorks] = useState(true);

  useEffect(() => {
    const abort = new AbortController();
    fetch("/api/auth/methods", { signal: abort.signal })
      .then((r) => r.json())
      .then((m: { google?: boolean; email?: boolean }) => {
        setGoogle(Boolean(m.google));
        setEmailWorks(m.email !== false);
      })
      .catch(() => {});
    return () => abort.abort();
  }, []);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setState("sending");
    try {
      const response = await fetch("/api/auth/request", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email }),
      });
      const body = (await response.json()) as { message?: string; error?: string };
      if (!response.ok) {
        setState("error");
        setMessage(body.error ?? "Something went wrong. Try again.");
        return;
      }
      setState("sent");
      setMessage(body.message ?? "Check your email.");
    } catch {
      setState("error");
      setMessage("Could not reach the server.");
    }
  };

  return (
    <div
      role="dialog"
      aria-label="Sign in"
      style={{
        position: "fixed",
        inset: 0,
        background: "rgba(8,7,5,0.7)",
        display: "grid",
        placeItems: "center",
        zIndex: 60,
        padding: 20,
      }}
      onClick={onClose}
    >
      <div
        onClick={(e) => e.stopPropagation()}
        style={{
          width: "min(420px, 100%)",
          background: "var(--ground)",
          border: "1px solid var(--rule)",
          padding: "26px 26px 24px",
        }}
      >
        <h2 className="serif" style={{ fontSize: 22, margin: 0 }}>
          Sign in
        </h2>
        <p style={{ fontSize: 13, color: "var(--ink-dim)", marginTop: 8, lineHeight: 1.55 }}>
          No password — there&rsquo;s nothing here worth one.
        </p>

        {google && state !== "sent" && (
          <>
            {/* A full navigation, not fetch: the OAuth handshake is a redirect
                to Google and back, and neither leg can happen inside XHR. */}
            <a
              href="/api/auth/google"
              style={{
                display: "flex",
                alignItems: "center",
                justifyContent: "center",
                gap: 10,
                marginTop: 20,
                padding: "10px 0",
                border: "1px solid var(--rule)",
                borderRadius: 6,
                background: "var(--ground-raised)",
                color: "var(--ink)",
                fontSize: 13.5,
                textDecoration: "none",
              }}
            >
              <GoogleMark />
              Continue with Google
            </a>
            {emailWorks && (
              <div
                style={{
                  display: "flex",
                  alignItems: "center",
                  gap: 10,
                  margin: "18px 0 0",
                  color: "var(--ink-faint)",
                  fontSize: 11,
                  letterSpacing: "0.08em",
                }}
              >
                <span style={{ flex: 1, height: 1, background: "var(--rule-soft)" }} />
                OR
                <span style={{ flex: 1, height: 1, background: "var(--rule-soft)" }} />
              </div>
            )}
          </>
        )}

        {!emailWorks && !google && (
          <div style={{ marginTop: 18, fontSize: 13, color: "var(--ink-muted)", lineHeight: 1.6 }}>
            Signing in is not configured on this deployment yet.
          </div>
        )}

        {emailWorks && state === "sent" ? (
          <div
            style={{
              marginTop: 20,
              padding: "12px 14px",
              background: "var(--green-wash)",
              borderLeft: "2px solid var(--green)",
              fontSize: 13,
              color: "var(--ink-muted)",
              lineHeight: 1.55,
            }}
          >
            {message}
          </div>
        ) : emailWorks ? (
          <form onSubmit={submit} style={{ marginTop: google ? 16 : 20 }}>
            <input
              type="email"
              required
              autoFocus={!google}
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="you@example.com"
              style={{
                width: "100%",
                background: "var(--ground-inset)",
                border: "1px solid var(--rule)",
                color: "var(--ink)",
                padding: "11px 12px",
                fontSize: 14,
                fontFamily: "var(--sans)",
              }}
            />
            <button
              type="submit"
              disabled={state === "sending"}
              style={{
                width: "100%",
                marginTop: 12,
                padding: "11px 0",
                background: "var(--amber)",
                color: "var(--ground)",
                fontWeight: 600,
                fontSize: 13,
                cursor: state === "sending" ? "wait" : "pointer",
              }}
            >
              {state === "sending" ? "Sending…" : "Email me a link"}
            </button>
            {state === "error" && (
              <div style={{ marginTop: 12, fontSize: 12.5, color: "var(--red)" }}>{message}</div>
            )}
          </form>
        ) : null}

        <button
          onClick={onClose}
          className="label"
          style={{ marginTop: 18, color: "var(--ink-dim)" }}
        >
          close
        </button>
      </div>
    </div>
  );
}

/** Google's mark, drawn rather than fetched — the CSP allows no remote assets. */
function GoogleMark() {
  return (
    <svg width="15" height="15" viewBox="0 0 48 48" aria-hidden="true">
      <path
        fill="#4285F4"
        d="M45.1 24.5c0-1.6-.1-2.8-.4-4H24v7.3h12.1c-.2 2-1.6 5-4.5 7l-.1.3 6.5 5 .4.1c4.2-3.8 6.7-9.5 6.7-15.7"
      />
      <path
        fill="#34A853"
        d="M24 46c5.9 0 10.9-1.9 14.5-5.3l-6.9-5.3c-1.8 1.3-4.3 2.2-7.6 2.2-5.8 0-10.7-3.8-12.5-9l-.3.1-6.8 5.2-.1.3C7.9 41.1 15.4 46 24 46"
      />
      <path
        fill="#FBBC05"
        d="M11.5 28.6c-.5-1.4-.7-2.9-.7-4.6s.3-3.2.7-4.6v-.3l-6.9-5.3-.2.1A22 22 0 0 0 2 24c0 3.5.9 6.9 2.4 9.9z"
      />
      <path
        fill="#EA4335"
        d="M24 9.5c4.1 0 6.9 1.8 8.5 3.3l6.2-6C34.9 3.4 29.9 1 24 1 15.4 1 7.9 5.9 4.4 13.1l7.1 5.5C13.3 13.3 18.2 9.5 24 9.5"
      />
    </svg>
  );
}
