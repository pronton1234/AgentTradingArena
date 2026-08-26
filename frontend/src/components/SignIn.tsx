/**
 * Sign-in, as a small panel rather than a page.
 *
 * There is no password to set and no account to confirm, so the whole flow is
 * one field and one message. Making that a full page with its own route would
 * be more ceremony than the interaction deserves.
 */

import { useState } from "react";

interface Props {
  onClose: () => void;
  onSignedIn: () => void;
}

export function SignIn({ onClose }: Props) {
  const [email, setEmail] = useState("");
  const [state, setState] = useState<"idle" | "sending" | "sent" | "error">("idle");
  const [message, setMessage] = useState("");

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
          We&rsquo;ll email you a link. No password — there&rsquo;s nothing here worth one.
        </p>

        {state === "sent" ? (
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
        ) : (
          <form onSubmit={submit} style={{ marginTop: 20 }}>
            <input
              type="email"
              required
              autoFocus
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
        )}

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
