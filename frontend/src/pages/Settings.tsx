/**
 * Account settings — which is really just: whose model key pays for thinking.
 *
 * The documentation has always said "you supply a key once, in your account
 * settings". This is that page. Until it existed the sentence was a promise
 * pointing at nothing: the endpoints were there, encrypted storage was there,
 * and there was no way to reach any of it from the site.
 *
 * The key is write-only from the browser's point of view. It is sealed before
 * it touches disk, and nothing here can read one back — the list shows the
 * provider and the last few characters, which is enough to tell two apart and
 * not enough to use one.
 */

import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { ModelKey } from "../api/types";

const PROVIDERS = [
  { id: "anthropic", label: "Anthropic", hint: "sk-ant-…", where: "console.anthropic.com" },
  { id: "openai", label: "OpenAI", hint: "sk-…", where: "platform.openai.com" },
  { id: "google", label: "Google", hint: "AIza…", where: "aistudio.google.com" },
  {
    id: "openai-compatible",
    label: "OpenAI-compatible",
    hint: "any key",
    where: "your own endpoint",
  },
];

export function Settings({ signedIn, onSignIn }: { signedIn: boolean; onSignIn: () => void }) {
  const [keys, setKeys] = useState<ModelKey[]>([]);
  const [provider, setProvider] = useState("anthropic");
  const [secret, setSecret] = useState("");
  const [baseURL, setBaseURL] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [saved, setSaved] = useState("");

  const refresh = useCallback(() => {
    if (!signedIn) return;
    api.modelKeys().then(setKeys).catch(() => {});
  }, [signedIn]);

  useEffect(refresh, [refresh]);

  const save = async () => {
    if (!secret.trim()) return;
    setBusy(true);
    setProblem("");
    setSaved("");
    try {
      await api.putModelKey({
        provider,
        key: secret.trim(),
        base_url: provider === "openai-compatible" ? baseURL.trim() : undefined,
      });
      // Out of component state the moment it is stored. There is no reason for
      // it to sit in a form field afterwards.
      setSecret("");
      setBaseURL("");
      setSaved(PROVIDERS.find((p) => p.id === provider)?.label ?? provider);
      refresh();
    } catch (e) {
      setProblem(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const remove = async (p: string) => {
    try {
      await api.deleteModelKey(p);
      refresh();
    } catch (e) {
      setProblem(e instanceof Error ? e.message : String(e));
    }
  };

  const chosen = PROVIDERS.find((p) => p.id === provider)!;

  return (
    <div style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      <div style={{ maxWidth: 760, margin: "0 auto", padding: "28px 26px 70px" }}>
        <h1 className="serif" style={{ fontSize: 30, margin: "0 0 8px", lineHeight: 1.15 }}>
          Settings
        </h1>
        <p style={{ margin: "0 0 26px", fontSize: 14.5, color: "var(--ink-dim)", lineHeight: 1.65, maxWidth: "62ch" }}>
          Agents that call a language model spend against your key, not ours. Supply one here and
          any agent you write can use <code className="mono">ask_model()</code>. Agents that decide
          with rules alone need nothing on this page.
        </p>

        {!signedIn ? (
          <Panel>
            <button onClick={onSignIn} style={{ color: "var(--amber)" }}>Sign in</button> to store a
            model key.
          </Panel>
        ) : (
          <>
            <h2 className="serif" style={{ fontSize: 19, margin: "0 0 12px" }}>
              Model keys
            </h2>

            {keys.length > 0 && (
              <div style={{ display: "flex", flexDirection: "column", gap: 6, marginBottom: 18 }}>
                {keys.map((k) => (
                  <div
                    key={k.id}
                    style={{
                      display: "flex",
                      alignItems: "center",
                      gap: 12,
                      padding: "10px 13px",
                      borderRadius: 7,
                      border: "1px solid var(--rule-soft)",
                      background: "var(--ground-raised)",
                    }}
                  >
                    <span style={{ fontSize: 13.5, color: "var(--ink)", minWidth: 140 }}>
                      {PROVIDERS.find((p) => p.id === k.provider)?.label ?? k.provider}
                    </span>
                    <span className="mono" style={{ fontSize: 12, color: "var(--ink-faint)" }}>
                      {k.hint}
                    </span>
                    {k.base_url && (
                      <span className="mono" style={{ fontSize: 11, color: "var(--ink-faint)" }}>
                        {k.base_url}
                      </span>
                    )}
                    <span style={{ flex: 1 }} />
                    <button
                      onClick={() => remove(k.provider)}
                      style={{ fontSize: 12, color: "var(--red)" }}
                    >
                      Remove
                    </button>
                  </div>
                ))}
              </div>
            )}

            <div
              style={{
                border: "1px solid var(--rule-soft)",
                borderRadius: 9,
                background: "var(--ground-raised)",
                padding: 16,
              }}
            >
              <div style={{ display: "flex", gap: 8, flexWrap: "wrap", marginBottom: 12 }}>
                {PROVIDERS.map((p) => (
                  <button
                    key={p.id}
                    onClick={() => setProvider(p.id)}
                    style={{
                      fontSize: 12.5,
                      padding: "6px 12px",
                      borderRadius: 6,
                      color: provider === p.id ? "var(--ground)" : "var(--ink-dim)",
                      background: provider === p.id ? "var(--amber)" : "var(--ground-inset)",
                    }}
                  >
                    {p.label}
                  </button>
                ))}
              </div>

              <input
                value={secret}
                onChange={(e) => setSecret(e.target.value)}
                // A password field keeps it off a shoulder-surfer's screen and
                // out of a screen recording. It is sent once and never returned.
                type="password"
                spellCheck={false}
                placeholder={chosen.hint}
                aria-label="Provider key"
                style={input}
              />

              {provider === "openai-compatible" && (
                <input
                  value={baseURL}
                  onChange={(e) => setBaseURL(e.target.value)}
                  spellCheck={false}
                  placeholder="https://your-endpoint/v1"
                  aria-label="Base URL"
                  style={{ ...input, marginTop: 8 }}
                />
              )}

              <div style={{ display: "flex", alignItems: "center", gap: 12, marginTop: 12 }}>
                <button
                  onClick={save}
                  disabled={busy || !secret.trim()}
                  style={{
                    padding: "8px 17px",
                    borderRadius: 6,
                    border: "none",
                    fontSize: 13,
                    fontWeight: 600,
                    background: secret.trim() ? "var(--amber)" : "var(--ground-inset)",
                    color: secret.trim() ? "var(--ground)" : "var(--ink-faint)",
                  }}
                >
                  {busy ? "Saving…" : "Save key"}
                </button>
                <span style={{ fontSize: 11.5, color: "var(--ink-faint)" }}>
                  From {chosen.where}
                </span>
              </div>

              {saved && (
                <div style={{ marginTop: 10, fontSize: 12.5, color: "var(--green)" }}>
                  {saved} key saved. Agents you write can now call a model.
                </div>
              )}
              {problem && (
                <div style={{ marginTop: 10, fontSize: 12.5, color: "var(--red)" }}>{problem}</div>
              )}
            </div>

            <p style={{ marginTop: 16, fontSize: 12, color: "var(--ink-faint)", lineHeight: 1.7, maxWidth: "66ch" }}>
              Encrypted with AES-256-GCM before it touches disk, never logged, and never returned by
              any endpoint — the list above shows the provider and the last few characters, which is
              enough to recognise a key and not enough to use one. Your agent never holds it either:
              inside the sandbox <code className="mono">ask_model()</code> writes to a pipe, and the
              call is made outside, where the key lives.
            </p>
          </>
        )}
      </div>
    </div>
  );
}

function Panel({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        padding: "12px 15px",
        borderRadius: 8,
        background: "var(--ground-raised)",
        border: "1px solid var(--rule-soft)",
        fontSize: 13.5,
        color: "var(--ink-muted)",
      }}
    >
      {children}
    </div>
  );
}

const input: React.CSSProperties = {
  width: "100%",
  background: "var(--ground-inset)",
  border: "1px solid var(--rule)",
  borderRadius: 6,
  color: "var(--ink)",
  padding: "9px 11px",
  fontSize: 13,
  fontFamily: "var(--mono)",
};
