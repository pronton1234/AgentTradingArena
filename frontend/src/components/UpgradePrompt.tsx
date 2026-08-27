/**
 * What somebody sees when their plan does not cover what they just tried.
 *
 * The refusal text comes from the server, not from here. The rule and its
 * explanation live in one place, so a limit that changes cannot leave a stale
 * sentence behind in the UI telling somebody the wrong thing.
 */

import type { ApiError } from "../api/client";

export function UpgradePrompt({
  error,
  onUpgrade,
  onDismiss,
}: {
  error: ApiError;
  onUpgrade: () => void;
  onDismiss?: () => void;
}) {
  return (
    <div
      style={{
        margin: "16px 0",
        padding: "15px 17px",
        borderRadius: 9,
        border: "1px solid var(--amber-dim)",
        background: "var(--amber-wash)",
      }}
    >
      <div
        className="label"
        style={{ fontSize: 10, letterSpacing: "0.09em", color: "var(--ink-dim)", marginBottom: 6 }}
      >
        Not on this plan
      </div>
      <div style={{ fontSize: 14, color: "var(--ink)", lineHeight: 1.6, marginBottom: 13 }}>
        {error.message}
      </div>
      <div style={{ display: "flex", gap: 9, flexWrap: "wrap" }}>
        <button
          onClick={onUpgrade}
          style={{
            padding: "8px 16px",
            borderRadius: 6,
            border: "none",
            background: "var(--amber)",
            color: "var(--ground)",
            fontSize: 13,
            fontWeight: 600,
          }}
        >
          {error.upgrade === "free" ? "Sign in" : "See plans"}
        </button>
        {onDismiss && (
          <button
            onClick={onDismiss}
            style={{ padding: "8px 12px", fontSize: 12.5, color: "var(--ink-dim)" }}
          >
            Not now
          </button>
        )}
      </div>
    </div>
  );
}
