/**
 * Write an agent.
 *
 * The flow is: describe it, read the code, look at the shape, run it once.
 * Those four things are on screen together because they answer the question a
 * new user actually has — "did it build what I asked for?" — and no amount of
 * prose answers that as well as the diagram and a real decision do.
 *
 * Nothing is stored until a signed-in user saves. Anonymous visitors can
 * generate and run all they like; that is the demo.
 */

import { useCallback, useRef, useState } from "react";
import { CodeEditor } from "../components/CodeEditor";
import { GraphLegend, GraphView } from "../components/GraphView";
import { ApiError, api } from "../api/client";
import { UpgradePrompt } from "../components/UpgradePrompt";
import { BuildChat } from "../components/BuildChat";
import { BuildPreview } from "../components/BuildPreview";
import type { AgentVersion, AuthoredAgent, BuildTurn, SavedAgent } from "../api/types";


/**
 * A minimal agent, for someone who would rather write it than describe it.
 *
 * It runs as-is, so the editor opens on something that already passes rather
 * than on an empty file and an error.
 */
const STARTER = `"""My agent."""

from arena_agents.sdk import (
    AgentState, StateGraph, START, END,
    symbols, quote, technicals, position,
    size_for, buy, sell, hold, say,
)


def decide(state: AgentState) -> AgentState:
    for symbol in symbols(state):
        tech = technicals(state, symbol)
        rsi = tech.get("rsi")
        if rsi is None:
            continue

        if rsi < 30 and position(state, symbol) == 0:
            qty = size_for(state, symbol, 0.15)
            if qty > 0:
                return {
                    **say(state, f"{symbol} looks oversold at RSI {rsi:.0f}"),
                    "actions": [buy(symbol, qty)],
                }

        if rsi > 70 and position(state, symbol) > 0:
            return {
                **say(state, f"{symbol} looks overbought at RSI {rsi:.0f}"),
                "actions": [sell(symbol, position(state, symbol))],
            }

    return {**say(state, "nothing worth doing"), "actions": [hold()]}


def build():
    graph = StateGraph(AgentState)
    graph.add_node("decide", decide)
    graph.add_edge(START, "decide")
    graph.add_edge("decide", END)
    return graph.compile()
`;

type Status =
  | { kind: "idle" }
  | { kind: "generating" }
  | { kind: "validating" }
  | { kind: "saving" }
  | { kind: "error"; message: string }
  | { kind: "saved"; name: string };

export function Author({
  signedIn,
  onSignIn,
  onSeePlans,
}: {
  signedIn: boolean;
  onSignIn: () => void;
  onSeePlans: () => void;
}) {
  const [code, setCode] = useState("");
  const [result, setResult] = useState<AuthoredAgent | null>(null);
  const [status, setStatus] = useState<Status>({ kind: "idle" });
  const [agent, setAgent] = useState<SavedAgent | null>(null);
  const [versions, setVersions] = useState<AgentVersion[]>([]);
  const [name, setName] = useState("");
  const [paywall, setPaywall] = useState<ApiError | null>(null);
  // The conversation. Held here rather than in the chat component because the
  // code and the transcript are two views of the same thing: a turn is only
  // real once the edit it asked for has been applied.
  const [turns, setTurns] = useState<BuildTurn[]>([]);

  // Validation is only meaningful for the code as it stands now. A response
  // that arrives after the user has typed on is stale, and showing its error
  // next to different code is worse than showing nothing.
  const validationSeq = useRef(0);
  // The last code this page put into the editor itself, to tell our own writes
  // apart from somebody typing. See editCode.
  const applied = useRef("");

  const busy =
    status.kind === "generating" || status.kind === "validating" || status.kind === "saving";

  /**
   * One message in the builder conversation.
   *
   * The first writes the agent; every one after edits it. Routing both through
   * here keeps the transcript and the code in step — there is no path where a
   * message is recorded but the edit did not happen, or the reverse.
   */
  const send = async (message: string) => {
    if (busy) return;
    const history = turns;
    setTurns((prev) => [...prev, { role: "user", content: message }]);
    setStatus({ kind: "generating" });
    setResult(null);
    setPaywall(null);

    try {
      const editing = code.trim().length > 0;
      const next = editing
        ? await api.reviseAgent(code, message, history)
        : await api.generateAgent(message);

      applied.current = next.code;
      setCode(next.code);
      setResult(next);
      setStatus({ kind: "idle" });
      if (!name && next.summary) setName(suggestName(next.summary));
      setTurns((prev) => [
        ...prev,
        {
          role: "assistant",
          content:
            next.said ||
            (editing ? "Updated the agent." : next.summary || "Wrote the agent."),
          ok: next.ok,
        },
      ]);
    } catch (err) {
      // The failure belongs in the conversation, not only in a banner: it is
      // an answer to what was just asked, and it should stay there when the
      // next thing is tried.
      if (err instanceof ApiError && err.isPaywall) {
        setPaywall(err);
        setStatus({ kind: "idle" });
      } else {
        setStatus({ kind: "error", message: errorText(err) });
      }
      setTurns((prev) => [
        ...prev,
        { role: "assistant", content: errorText(err), ok: false, failed: true },
      ]);
    }
  };

  const validate = useCallback(async (source: string) => {
    if (!source.trim()) return;
    const seq = ++validationSeq.current;
    setStatus({ kind: "validating" });
    try {
      const checked = await api.validateAgent(source);
      if (seq !== validationSeq.current) return; // superseded
      setResult(checked);
      setStatus({ kind: "idle" });
    } catch (err) {
      if (seq !== validationSeq.current) return;
      setStatus({ kind: "error", message: errorText(err) });
    }
  }, []);

  const save = async () => {
    if (!code.trim() || busy) return;
    if (!signedIn) {
      onSignIn();
      return;
    }
    const agentName = name.trim();
    if (!agentName) {
      setStatus({ kind: "error", message: "Give the agent a name first." });
      return;
    }
    setStatus({ kind: "saving" });
    try {
      const graph = result ? { nodes: result.nodes, edges: result.edges } : undefined;
      if (agent) {
        await api.saveAgentVersion(agent.id, {
          code,
          summary: result?.summary,
          graph,
        });
        setVersions(await api.agentVersions(agent.id));
        setStatus({ kind: "saved", name: agent.name });
      } else {
        const created = await api.saveNewAgent({
          name: agentName,
          code,
          // What this agent was asked to be, in the owner's words.
          description: turns.filter((t) => t.role === "user").map((t) => t.content).join("\n\n"),
          summary: result?.summary,
          graph,
        });
        setAgent(created.agent);
        setVersions(await api.agentVersions(created.agent.id));
        setStatus({ kind: "saved", name: created.agent.name });
      }
    } catch (err) {
      setStatus({ kind: "error", message: errorText(err) });
    }
  };

  const restore = async (version: number) => {
    if (!agent) return;
    try {
      const restored = await api.restoreAgentVersion(agent.id, version);
      applied.current = restored.code ?? "";
      setCode(restored.code ?? "");
      setVersions(await api.agentVersions(agent.id));
      void validate(restored.code ?? "");
    } catch (err) {
      setStatus({ kind: "error", message: errorText(err) });
    }
  };

  // Clear a stale verdict the moment the code changes, so a green tick never
  // sits beside code that has not been run.
  /**
   * A person typing in the editor invalidates the last validation — the graph
   * and the sample decision describe code that no longer exists.
   *
   * Replacing the document ourselves after a revision does not: that result is
   * the one that describes the new code. The editor cannot tell the two apart
   * and fires onChange for both, so we remember what we put there and ignore
   * the echo. Without this, every revision drew its own graph and then
   * immediately erased it.
   */
  const editCode = (next: string) => {
    setCode(next);
    if (next === applied.current) return;
    if (result) setResult(null);
    if (status.kind === "saved" || status.kind === "error") setStatus({ kind: "idle" });
  };

  return (
    <div style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      <div style={{ maxWidth: 1240, margin: "0 auto", padding: "28px 26px 60px" }}>
        <Header />

        {/* The conversation replaces the one-shot prompt box. Building an
            agent is a series of decisions, and a single text field could only
            ever capture the first one. */}
        <div
          style={{
            height: 340,
            margin: "0 0 18px",
            border: "1px solid var(--rule-soft)",
            borderRadius: 9,
            background: "var(--ground-raised)",
            overflow: "hidden",
          }}
        >
          <BuildChat
            turns={turns}
            busy={status.kind === "generating"}
            hasAgent={code.trim().length > 0}
            disabled={busy && status.kind !== "generating"}
            onSend={send}
          />
        </div>

        {turns.length === 0 && !code && (
          <button
            onClick={() => {
              applied.current = STARTER;
              setCode(STARTER);
              void validate(STARTER);
            }}
            style={{ fontSize: 12, color: "var(--ink-dim)", marginBottom: 16 }}
          >
            or start from a working example and edit it yourself &rarr;
          </button>
        )}

        {paywall && (
          <UpgradePrompt
            error={paywall}
            onUpgrade={paywall.upgrade === "free" ? onSignIn : onSeePlans}
            onDismiss={() => setPaywall(null)}
          />
        )}
        {status.kind === "error" && <Banner tone="bad">{status.message}</Banner>}
        {status.kind === "saved" && (
          <Banner tone="good">
            Saved as <strong>{status.name}</strong>
            {versions.length > 0 && ` — version ${versions[0]?.version}`}.
          </Banner>
        )}

        {(code || status.kind === "generating") && (
          <Workbench
            code={code}
            onCodeChange={editCode}
            onValidate={() => void validate(code)}
            result={result}
            generating={status.kind === "generating"}
            validating={status.kind === "validating"}
          />
        )}

        {code && (
          <SaveBar
            name={name}
            onName={setName}
            onSave={save}
            saving={status.kind === "saving"}
            signedIn={signedIn}
            existing={agent}
            validated={result?.ok ?? false}
            disabled={busy}
          />
        )}

        {versions.length > 1 && <History versions={versions} onRestore={restore} />}
      </div>
    </div>
  );
}

// --- pieces ----------------------------------------------------------------

function Header() {
  return (
    <div style={{ marginBottom: 22 }}>
      <h1 className="serif" style={{ fontSize: 32, margin: "0 0 8px", lineHeight: 1.15 }}>
        Describe a trading agent.
      </h1>
      <p style={{ margin: 0, color: "var(--ink-dim)", fontSize: 14, maxWidth: 620 }}>
        You get real Python — a LangGraph agent shaped the way you described it, not a preset with
        your words pasted in. Read it, edit it, watch it make one decision.
      </p>
    </div>
  );
}


function Workbench({
  code,
  onCodeChange,
  onValidate,
  result,
  generating,
  validating,
}: {
  code: string;
  onCodeChange: (v: string) => void;
  onValidate: () => void;
  result: AuthoredAgent | null;
  generating: boolean;
  validating: boolean;
}) {
  return (
    // The code needs the room; the diagram needs enough to be legible. Below
    // 900px there is not enough of either, so .workbench stacks them.
    <div className="workbench">
      <Panel
        title="agent.py"
        action={
          <button
            onClick={onValidate}
            disabled={validating || !code.trim()}
            style={{ fontSize: 11.5, color: "var(--amber)" }}
          >
            {validating ? "running…" : "run it once"}
          </button>
        }
      >
        <div style={{ height: 460, minWidth: 0 }}>
          {generating && !code ? (
            <Waiting>Writing the agent…</Waiting>
          ) : (
            <CodeEditor value={code} onChange={onCodeChange} />
          )}
        </div>
      </Panel>

      <div style={{ display: "flex", flexDirection: "column", gap: 18, minWidth: 0 }}>
        <Panel title="Shape">
          <div style={{ padding: "6px 10px 12px" }}>
            <GraphView
              nodes={result?.nodes ?? []}
              edges={result?.edges ?? []}
              empty={
                generating
                  ? "Drawing once the agent is written."
                  : "Run it once to see its shape."
              }
            />
            {result && result.nodes.length > 0 && (
              <div style={{ marginTop: 10 }}>
                <GraphLegend />
              </div>
            )}
          </div>
        </Panel>

        <Panel title="How it does">
          <div style={{ padding: "10px 12px 12px" }}>
            <BuildPreview code={code} ok={Boolean(result?.ok)} />
          </div>
        </Panel>

        <Verdict result={result} validating={validating} />
      </div>
    </div>
  );
}

function Verdict({ result, validating }: { result: AuthoredAgent | null; validating: boolean }) {
  if (validating) {
    return (
      <Panel title="Result">
        <Waiting>Running one decision…</Waiting>
      </Panel>
    );
  }
  if (!result) {
    return (
      <Panel title="Result">
        <div style={{ padding: 16, fontSize: 12.5, color: "var(--ink-faint)", lineHeight: 1.6 }}>
          Every agent is compiled and made to trade one real market snapshot before it can be saved.
        </div>
      </Panel>
    );
  }

  if (!result.ok) {
    return (
      <Panel title="Result" tone="bad">
        <div style={{ padding: "12px 14px" }}>
          <p style={{ margin: "0 0 10px", fontSize: 12.5, color: "var(--red)" }}>
            It did not run. The error is below — edit the code, or describe it differently and write
            it again.
          </p>
          <pre
            style={{
              margin: 0,
              maxHeight: 200,
              overflow: "auto",
              fontFamily: "var(--mono)",
              fontSize: 11,
              lineHeight: 1.5,
              color: "var(--ink-muted)",
              background: "var(--ground-inset)",
              border: "1px solid var(--rule)",
              borderRadius: 4,
              padding: 10,
              whiteSpace: "pre-wrap",
              wordBreak: "break-word",
            }}
          >
            {result.error}
          </pre>
        </div>
      </Panel>
    );
  }

  const actions = result.sample?.actions ?? [];
  return (
    <Panel title="Result" tone="good">
      <div style={{ padding: "12px 14px", fontSize: 12.5, lineHeight: 1.6 }}>
        <p style={{ margin: "0 0 10px", color: "var(--green)" }}>
          It runs. Given one real market snapshot, it decided:
        </p>
        <blockquote
          style={{
            margin: "0 0 12px",
            paddingLeft: 11,
            borderLeft: "2px solid var(--rule)",
            color: "var(--ink)",
          }}
        >
          {result.sample?.thesis || "—"}
        </blockquote>
        <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
          {actions.length === 0 ? (
            <Tag>no action</Tag>
          ) : (
            actions.map((a, i) => <Tag key={i}>{describeAction(a)}</Tag>)
          )}
        </div>
      </div>
    </Panel>
  );
}

function SaveBar({
  name,
  onName,
  onSave,
  saving,
  signedIn,
  existing,
  validated,
  disabled,
}: {
  name: string;
  onName: (v: string) => void;
  onSave: () => void;
  saving: boolean;
  signedIn: boolean;
  existing: SavedAgent | null;
  validated: boolean;
  disabled: boolean;
}) {
  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 12,
        marginTop: 18,
        padding: "13px 15px",
        background: "var(--ground-raised)",
        border: "1px solid var(--rule)",
        borderRadius: 6,
        flexWrap: "wrap",
      }}
    >
      {existing ? (
        <span style={{ fontSize: 13, color: "var(--ink-muted)", minWidth: 0 }}>
          Saving a new version of <strong style={{ color: "var(--ink)" }}>{existing.name}</strong>
        </span>
      ) : (
        <input
          value={name}
          onChange={(e) => onName(e.target.value)}
          placeholder="name your agent"
          spellCheck={false}
          style={{
            flex: "1 1 200px",
            minWidth: 0,
            background: "var(--ground-inset)",
            border: "1px solid var(--rule)",
            borderRadius: 5,
            padding: "8px 11px",
            color: "var(--ink)",
            font: "inherit",
            fontSize: 13,
          }}
        />
      )}
      <button
        onClick={onSave}
        disabled={disabled}
        style={{
          background: validated ? "var(--amber)" : "var(--ground-inset)",
          color: validated ? "var(--ground)" : "var(--ink-dim)",
          border: validated ? "none" : "1px solid var(--rule)",
          borderRadius: 5,
          padding: "8px 18px",
          fontSize: 13,
          whiteSpace: "nowrap",
        }}
      >
        {saving ? "Saving…" : signedIn ? "Save agent" : "Sign in to save"}
      </button>
      {!validated && (
        <span style={{ fontSize: 11.5, color: "var(--ink-faint)" }}>
          Run it first — you can still save code that fails, but it will not compete until it runs.
        </span>
      )}
    </div>
  );
}

function History({
  versions,
  onRestore,
}: {
  versions: AgentVersion[];
  onRestore: (version: number) => void;
}) {
  return (
    <div style={{ marginTop: 26 }}>
      <h2 className="label" style={{ color: "var(--ink-label)", margin: "0 0 10px" }}>
        History
      </h2>
      <div style={{ display: "flex", flexDirection: "column", gap: 1 }}>
        {versions.map((v) => (
          <div
            key={v.id}
            style={{
              display: "flex",
              alignItems: "center",
              gap: 12,
              padding: "9px 13px",
              background: v.is_current ? "var(--amber-wash)" : "var(--ground-raised)",
              fontSize: 12.5,
              flexWrap: "wrap",
            }}
          >
            <span className="num" style={{ color: "var(--ink-dim)", minWidth: 26 }}>
              v{v.version}
            </span>
            <span style={{ color: "var(--ink-muted)", flex: "1 1 160px", minWidth: 0 }}>
              {v.summary || v.description || "no description"}
            </span>
            <span className="num" style={{ fontSize: 11, color: "var(--ink-faint)" }}>
              {new Date(v.created_at).toLocaleString()}
            </span>
            {v.is_current ? (
              <span className="label" style={{ color: "var(--amber)" }}>
                current
              </span>
            ) : (
              <button
                onClick={() => onRestore(v.version)}
                style={{ fontSize: 11.5, color: "var(--ink-dim)" }}
              >
                restore
              </button>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}

// --- small parts -----------------------------------------------------------

function Panel({
  title,
  action,
  tone,
  children,
}: {
  title: string;
  action?: React.ReactNode;
  tone?: "good" | "bad";
  children: React.ReactNode;
}) {
  const accent =
    tone === "good" ? "var(--green)" : tone === "bad" ? "var(--red)" : "var(--rule)";
  return (
    <section
      style={{
        border: "1px solid var(--rule)",
        borderTop: `2px solid ${accent}`,
        borderRadius: 6,
        background: "var(--ground-raised)",
        overflow: "hidden",
        minWidth: 0,
      }}
    >
      <header
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          gap: 10,
          padding: "8px 13px",
          borderBottom: "1px solid var(--rule-soft)",
        }}
      >
        <span className="label" style={{ color: "var(--ink-label)" }}>
          {title}
        </span>
        {action}
      </header>
      {children}
    </section>
  );
}

function Waiting({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        display: "grid",
        placeItems: "center",
        minHeight: 120,
        height: "100%",
        color: "var(--ink-faint)",
        fontSize: 12.5,
      }}
    >
      {children}
    </div>
  );
}

function Tag({ children }: { children: React.ReactNode }) {
  return (
    <span
      className="num"
      style={{
        fontSize: 11,
        padding: "3px 9px",
        borderRadius: 3,
        background: "var(--ground-inset)",
        border: "1px solid var(--rule)",
        color: "var(--ink-muted)",
      }}
    >
      {children}
    </span>
  );
}

function Banner({ tone, children }: { tone: "good" | "bad"; children: React.ReactNode }) {
  return (
    <div
      role="status"
      style={{
        margin: "0 0 18px",
        padding: "10px 13px",
        borderRadius: 5,
        fontSize: 12.5,
        background: tone === "good" ? "var(--green-wash)" : "var(--red-wash)",
        color: tone === "good" ? "var(--green)" : "var(--red)",
      }}
    >
      {children}
    </div>
  );
}

// --- helpers ---------------------------------------------------------------

/** Render one action the way a person would say it. */
export function describeAction(action: Record<string, unknown>): string {
  const type = String(action.type ?? "action");
  if (type === "place_order") {
    const side = String(action.side ?? "");
    const qty = Number(action.qty ?? 0);
    const symbol = String(action.symbol ?? "");
    const size = qty >= 1 ? qty.toFixed(2) : qty.toPrecision(3);
    return `${side} ${size} ${symbol}`.trim();
  }
  if (type === "cancel_order") return "cancel an order";
  if (type === "write_note") {
    // The note's text is the interesting part — an agent that writes four of
    // them should show four different things, not "note to self" four times.
    const note = String(action.note ?? "").trim();
    if (!note) return "note to self";
    return note.length > 46 ? `${note.slice(0, 45)}…` : note;
  }
  if (type === "hold") return "hold";
  return type.replace(/_/g, " ");
}

/** A first guess at a name, from the module's own docstring. */
export function suggestName(summary: string): string {
  const words = summary
    .replace(/[^a-zA-Z0-9\s-]/g, " ")
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 3);
  return words.join("-").toLowerCase();
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}
