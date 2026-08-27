/**
 * The typographic kit every documentation page is written in.
 *
 * Pages import these rather than styling their own paragraphs, so the whole
 * site stays one document rather than seventeen. Headings carry a slug and a
 * `data-doc-heading` attribute; the layout reads those out of the DOM to build
 * the "On this page" rail, which means a page cannot add a section and forget
 * to list it.
 */

import { useState, type CSSProperties, type ReactNode } from "react";

export function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "");
}

function headingText(children: ReactNode): string {
  if (typeof children === "string") return children;
  if (Array.isArray(children)) return children.map(headingText).join("");
  return "";
}

export function H2({ children }: { children: ReactNode }) {
  const id = slugify(headingText(children));
  return (
    <h2
      id={id}
      data-doc-heading="2"
      className="serif"
      style={{
        fontSize: 24,
        fontWeight: 400,
        lineHeight: 1.2,
        margin: "42px 0 12px",
        scrollMarginTop: 24,
      }}
    >
      {children}
    </h2>
  );
}

export function H3({ children }: { children: ReactNode }) {
  const id = slugify(headingText(children));
  return (
    <h3
      id={id}
      data-doc-heading="3"
      style={{
        fontSize: 14.5,
        fontWeight: 600,
        letterSpacing: "0.01em",
        margin: "28px 0 8px",
        color: "var(--ink)",
        scrollMarginTop: 24,
      }}
    >
      {children}
    </h3>
  );
}

export function P({ children, dim }: { children: ReactNode; dim?: boolean }) {
  return (
    <p
      style={{
        margin: "0 0 14px",
        fontSize: 14.5,
        lineHeight: 1.75,
        color: dim ? "var(--ink-dim)" : "var(--ink-muted)",
      }}
    >
      {children}
    </p>
  );
}

export function Lead({ children }: { children: ReactNode }) {
  return (
    <p style={{ margin: "0 0 26px", fontSize: 16.5, lineHeight: 1.65, color: "var(--ink-dim)" }}>
      {children}
    </p>
  );
}

export function UL({ children }: { children: ReactNode }) {
  return (
    <ul
      style={{
        margin: "0 0 16px",
        paddingLeft: 20,
        color: "var(--ink-muted)",
        fontSize: 14.5,
        lineHeight: 1.75,
      }}
    >
      {children}
    </ul>
  );
}

export function OL({ children }: { children: ReactNode }) {
  return (
    <ol
      style={{
        margin: "0 0 16px",
        paddingLeft: 20,
        color: "var(--ink-muted)",
        fontSize: 14.5,
        lineHeight: 1.75,
      }}
    >
      {children}
    </ol>
  );
}

export function LI({ children }: { children: ReactNode }) {
  return <li style={{ marginBottom: 6 }}>{children}</li>;
}

export function Mono({ children, style }: { children: ReactNode; style?: CSSProperties }) {
  return (
    <code
      className="mono"
      style={{
        fontSize: "0.9em",
        background: "var(--ground-inset)",
        border: "1px solid var(--rule-faint)",
        borderRadius: 4,
        padding: "1px 5px",
        color: "var(--ink)",
        whiteSpace: "nowrap",
        ...style,
      }}
    >
      {children}
    </code>
  );
}

/**
 * A code block with the one affordance that matters: copying it.
 *
 * The label is the file or the shell it belongs in. Reading a snippet and not
 * knowing where it goes is the most common way documentation wastes somebody's
 * afternoon.
 */
export function Code({ children, label }: { children: string; label?: string }) {
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(children);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    } catch {
      // Clipboard access can be refused; the text is selectable either way.
    }
  };

  return (
    <div
      style={{
        margin: "0 0 18px",
        border: "1px solid var(--rule-soft)",
        borderRadius: 8,
        overflow: "hidden",
        background: "var(--ground-inset)",
      }}
    >
      <div
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          gap: 10,
          padding: "6px 8px 6px 12px",
          borderBottom: "1px solid var(--rule-faint)",
          background: "var(--ground-raised)",
        }}
      >
        <span
          className="mono"
          style={{ fontSize: 11, color: "var(--ink-faint)", letterSpacing: "0.03em" }}
        >
          {label ?? ""}
        </span>
        <button
          onClick={copy}
          style={{
            fontSize: 11,
            letterSpacing: "0.04em",
            textTransform: "uppercase",
            color: copied ? "var(--green)" : "var(--ink-faint)",
            padding: "3px 8px",
            borderRadius: 4,
            border: "1px solid var(--rule-soft)",
            background: "transparent",
          }}
        >
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre
        className="mono"
        style={{
          margin: 0,
          padding: "13px 14px",
          fontSize: 12.5,
          lineHeight: 1.65,
          color: "var(--ink-muted)",
          overflowX: "auto",
        }}
      >
        {children}
      </pre>
    </div>
  );
}

const TONES = {
  note: { edge: "var(--amber-dim)", wash: "var(--amber-wash)", label: "Note" },
  warn: { edge: "var(--red-dim)", wash: "var(--red-wash)", label: "Careful" },
  tip: { edge: "var(--green-dim)", wash: "var(--green-wash)", label: "Tip" },
} as const;

export function Callout({
  children,
  tone = "note",
  title,
}: {
  children: ReactNode;
  tone?: keyof typeof TONES;
  title?: string;
}) {
  const t = TONES[tone];
  return (
    <div
      style={{
        margin: "0 0 18px",
        padding: "11px 14px",
        borderLeft: `2px solid ${t.edge}`,
        borderRadius: "0 6px 6px 0",
        background: t.wash,
      }}
    >
      <div
        style={{
          fontSize: 10.5,
          letterSpacing: "0.09em",
          textTransform: "uppercase",
          color: "var(--ink-dim)",
          marginBottom: 5,
        }}
      >
        {title ?? t.label}
      </div>
      <div style={{ fontSize: 13.5, lineHeight: 1.7, color: "var(--ink-muted)" }}>{children}</div>
    </div>
  );
}

export function Table({ head, rows }: { head?: [string, string]; rows: [string, ReactNode][] }) {
  return (
    <div
      style={{
        margin: "0 0 18px",
        border: "1px solid var(--rule-soft)",
        borderRadius: 8,
        overflow: "hidden",
      }}
    >
      {head && (
        <div
          style={{
            display: "grid",
            gridTemplateColumns: "minmax(140px, 34%) 1fr",
            gap: 14,
            padding: "8px 14px",
            borderBottom: "1px solid var(--rule-soft)",
            background: "var(--ground-raised)",
            fontSize: 10.5,
            letterSpacing: "0.09em",
            textTransform: "uppercase",
            color: "var(--ink-label)",
          }}
        >
          <span>{head[0]}</span>
          <span>{head[1]}</span>
        </div>
      )}
      {rows.map(([k, v], i) => (
        <div
          key={k}
          style={{
            display: "grid",
            gridTemplateColumns: "minmax(140px, 34%) 1fr",
            gap: 14,
            padding: "9px 14px",
            borderTop: i === 0 ? "none" : "1px solid var(--rule-faint)",
            fontSize: 13.5,
            lineHeight: 1.6,
          }}
        >
          <span className="mono" style={{ color: "var(--ink)", fontSize: 12.5 }}>
            {k}
          </span>
          <span style={{ color: "var(--ink-muted)" }}>{v}</span>
        </div>
      ))}
    </div>
  );
}

/** The card grid the overview page is made of. */
export function Cards({ children }: { children: ReactNode }) {
  return (
    <div
      style={{
        display: "grid",
        gridTemplateColumns: "repeat(auto-fit, minmax(230px, 1fr))",
        gap: 12,
        margin: "0 0 22px",
      }}
    >
      {children}
    </div>
  );
}

export function Card({
  title,
  children,
  onClick,
}: {
  title: string;
  children: ReactNode;
  onClick: () => void;
}) {
  const [hover, setHover] = useState(false);
  return (
    <button
      onClick={onClick}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      style={{
        textAlign: "left",
        padding: "14px 15px",
        borderRadius: 9,
        border: `1px solid ${hover ? "var(--amber-dim)" : "var(--rule-soft)"}`,
        background: hover ? "var(--ground-float)" : "var(--ground-raised)",
        transition: "border-color 120ms, background 120ms",
      }}
    >
      <div
        className="serif"
        style={{ fontSize: 17, color: hover ? "var(--amber-bright)" : "var(--ink)", marginBottom: 5 }}
      >
        {title}
      </div>
      <div style={{ fontSize: 13, lineHeight: 1.6, color: "var(--ink-dim)" }}>{children}</div>
    </button>
  );
}

/** A numbered step, for pages that are a procedure rather than a description. */
export function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return (
    <section style={{ display: "flex", gap: 14, margin: "0 0 8px" }}>
      <div style={{ flexShrink: 0, width: 26, paddingTop: 2 }}>
        <div
          className="mono"
          style={{
            width: 24,
            height: 24,
            borderRadius: "50%",
            border: "1px solid var(--rule)",
            display: "grid",
            placeItems: "center",
            fontSize: 11.5,
            color: "var(--amber)",
          }}
        >
          {n}
        </div>
      </div>
      <div style={{ flex: 1, minWidth: 0 }}>
        <h3
          id={slugify(title)}
          data-doc-heading="3"
          style={{ fontSize: 15, fontWeight: 600, margin: "2px 0 8px", scrollMarginTop: 24 }}
        >
          {title}
        </h3>
        {children}
      </div>
    </section>
  );
}

/** An inline link to another documentation page. */
export function DocLink({ to, children }: { to: string; children: ReactNode }) {
  return (
    <a
      href={`#/docs/${to}`}
      style={{ color: "var(--amber)", textDecoration: "none", borderBottom: "1px solid var(--amber-dim)" }}
    >
      {children}
    </a>
  );
}
