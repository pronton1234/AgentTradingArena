/**
 * Plans, and where you currently stand against them.
 *
 * Every number on this page is served by the same code that enforces it. A
 * pricing page that restates the limits in its own words is a pricing page that
 * will eventually promise something the server refuses, and the person who
 * finds out is the person who just paid.
 */

import { useEffect, useState } from "react";
import { api } from "../api/client";
import { type Billing, type Plan } from "../api/types";
import { currentPlan, remainingLabel } from "../lib/plans";

export function Pricing({
  onSignIn,
  signedIn,
}: {
  onSignIn: () => void;
  signedIn: boolean;
}) {
  const [billing, setBilling] = useState<Billing | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    const abort = new AbortController();
    api
      .billing(abort.signal)
      .then(setBilling)
      .catch(() => {});
    return () => abort.abort();
  }, []);

  const choose = async (tier: string) => {
    if (!signedIn) {
      onSignIn();
      return;
    }
    setBusy(tier);
    setError("");
    try {
      // A full navigation, not fetch: checkout is Stripe's page, on Stripe's
      // domain, and it has to be a real page load.
      window.location.href = (await api.checkout(tier)).url;
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(null);
    }
  };

  const manage = async () => {
    setBusy("manage");
    try {
      window.location.href = (await api.billingPortal()).url;
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(null);
    }
  };

  return (
    <div style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      <div style={{ maxWidth: 980, margin: "0 auto", padding: "34px 26px 90px" }}>
        <h1 className="serif" style={{ fontSize: 34, margin: "0 0 10px", lineHeight: 1.12 }}>
          Plans
        </h1>
        <p style={{ margin: "0 0 8px", fontSize: 16, color: "var(--ink-dim)", lineHeight: 1.6, maxWidth: 560 }}>
          Watching the arena, reading the ladder and the documentation are free and always will be.
          Running the engine costs compute, so that is the part with a price on it.
        </p>

        {billing && !billing.enabled && (
          <Notice>
            Billing is switched off on this deployment — every limit below is open. The plans are
            shown because they describe what the product is, not because anything is being charged.
          </Notice>
        )}

        {billing?.usage && billing.enabled && (
          <Standing billing={billing} onManage={manage} busy={busy === "manage"} />
        )}

        {error && (
          <div style={{ margin: "16px 0 0", fontSize: 13, color: "var(--red)" }}>{error}</div>
        )}

        <div
          style={{
            display: "grid",
            gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))",
            gap: 14,
            marginTop: 26,
          }}
        >
          {(billing?.plans ?? []).map((plan) => (
            <PlanCard
              key={plan.tier}
              plan={plan}
              current={billing?.tier === plan.tier && billing.enabled}
              disabled={!billing?.enabled}
              busy={busy === plan.tier}
              onChoose={() => choose(plan.tier)}
            />
          ))}
        </div>

        <p style={{ marginTop: 26, fontSize: 12.5, color: "var(--ink-faint)", lineHeight: 1.7 }}>
          Paper trading only. No deposits, no custody, no real execution — every venue here is
          read-only market data and every fill is simulated. Cancel from Stripe&rsquo;s own screen at
          any time; a cancelled plan keeps working until the period you paid for runs out.
        </p>
      </div>
    </div>
  );
}

function Standing({
  billing,
  onManage,
  busy,
}: {
  billing: Billing;
  onManage: () => void;
  busy: boolean;
}) {
  const plan = currentPlan(billing);
  const remaining = remainingLabel(plan, billing.usage);

  return (
    <div
      style={{
        marginTop: 20,
        padding: "13px 16px",
        border: "1px solid var(--rule-soft)",
        borderRadius: 8,
        background: "var(--ground-raised)",
        display: "flex",
        alignItems: "center",
        justifyContent: "space-between",
        gap: 16,
        flexWrap: "wrap",
      }}
    >
      <div style={{ fontSize: 13.5, color: "var(--ink-muted)", lineHeight: 1.6 }}>
        You are on <strong style={{ color: "var(--amber)" }}>{plan?.name ?? billing.tier}</strong>
        {remaining && <> — {remaining}</>}
        {billing.subscription_status === "past_due" && (
          <span style={{ color: "var(--red)" }}> · a payment failed; Stripe will retry</span>
        )}
        {billing.subscription_status === "canceled" && (
          <span style={{ color: "var(--ink-dim)" }}> · cancelled, active until the period ends</span>
        )}
      </div>
      {billing.can_manage && (
        <button
          onClick={onManage}
          disabled={busy}
          style={{
            fontSize: 12.5,
            padding: "6px 12px",
            borderRadius: 6,
            border: "1px solid var(--rule)",
            color: "var(--ink-dim)",
            background: "transparent",
            whiteSpace: "nowrap",
          }}
        >
          {busy ? "Opening…" : "Manage or cancel"}
        </button>
      )}
    </div>
  );
}

function PlanCard({
  plan,
  current,
  disabled,
  busy,
  onChoose,
}: {
  plan: Plan;
  current: boolean;
  disabled: boolean;
  busy: boolean;
  onChoose: () => void;
}) {
  // Pro is the one most people should be on, so it is the one that looks like
  // a recommendation rather than one of three equal options.
  const featured = plan.tier === "pro";

  return (
    <div
      style={{
        display: "flex",
        flexDirection: "column",
        padding: "18px 18px 16px",
        borderRadius: 10,
        border: `1px solid ${featured ? "var(--amber-dim)" : "var(--rule-soft)"}`,
        background: featured ? "var(--ground-float)" : "var(--ground-raised)",
      }}
    >
      <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 8 }}>
        <span className="serif" style={{ fontSize: 21 }}>
          {plan.name}
        </span>
        {current && (
          <span
            className="label"
            style={{ fontSize: 10, color: "var(--green)", letterSpacing: "0.08em" }}
          >
            current
          </span>
        )}
      </div>

      <div style={{ margin: "8px 0 4px", display: "flex", alignItems: "baseline", gap: 5 }}>
        <span className="num" style={{ fontSize: 30, color: "var(--ink)" }}>
          {plan.price_cents === 0 ? "Free" : `$${plan.price_cents / 100}`}
        </span>
        {plan.price_cents > 0 && (
          <span style={{ fontSize: 12.5, color: "var(--ink-faint)" }}>/ month</span>
        )}
      </div>
      <div style={{ fontSize: 13, color: "var(--ink-dim)", marginBottom: 14, lineHeight: 1.5 }}>
        {plan.pitch}
      </div>

      <ul
        style={{
          listStyle: "none",
          padding: 0,
          margin: "0 0 18px",
          display: "flex",
          flexDirection: "column",
          gap: 7,
          flex: 1,
        }}
      >
        {plan.features.map((f) => (
          <li
            key={f}
            style={{
              fontSize: 13,
              color: "var(--ink-muted)",
              lineHeight: 1.5,
              display: "flex",
              gap: 8,
            }}
          >
            <span style={{ color: featured ? "var(--amber)" : "var(--ink-faint)" }}>·</span>
            <span>{f}</span>
          </li>
        ))}
      </ul>

      {plan.price_cents === 0 || current || disabled ? (
        <div
          style={{
            textAlign: "center",
            padding: "9px 0",
            fontSize: 12.5,
            color: "var(--ink-faint)",
            border: "1px solid var(--rule-faint)",
            borderRadius: 6,
          }}
        >
          {current ? "You are on this plan" : disabled ? "Not for sale here" : "No sign-up needed"}
        </div>
      ) : (
        <button
          onClick={onChoose}
          disabled={busy}
          style={{
            padding: "10px 0",
            borderRadius: 6,
            border: "none",
            background: featured ? "var(--amber)" : "var(--ground-inset)",
            color: featured ? "var(--ground)" : "var(--ink)",
            fontSize: 13.5,
            fontWeight: featured ? 600 : 400,
          }}
        >
          {busy ? "Opening Stripe…" : `Choose ${plan.name}`}
        </button>
      )}
    </div>
  );
}

function Notice({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        marginTop: 18,
        padding: "11px 14px",
        borderLeft: "2px solid var(--amber-dim)",
        borderRadius: "0 6px 6px 0",
        background: "var(--amber-wash)",
        fontSize: 13,
        color: "var(--ink-muted)",
        lineHeight: 1.65,
      }}
    >
      {children}
    </div>
  );
}
