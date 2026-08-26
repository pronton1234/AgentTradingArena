/**
 * What this is, without a paragraph.
 *
 * A visitor landing on a trading terminal needs three facts before anything
 * else makes sense: these are AI agents, the prices are real, and the money is
 * not. Three chips carry that faster than a sentence would, and they stay on
 * screen rather than being an intro you scroll past once.
 */

interface Props {
  agentCount: number;
  venues: string[];
  live: boolean;
}

export function Framing({ agentCount, venues, live }: Props) {
  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 10,
        padding: "10px 26px",
        borderBottom: "1px solid var(--rule)",
        background: "var(--ground-raised)",
        flexWrap: "wrap",
      }}
    >
      <Chip icon={<AgentIcon />} accent="var(--amber)">
        {agentCount} AI {agentCount === 1 ? "agent" : "agents"} competing
      </Chip>
      <Chip icon={<PulseIcon live={live} />} accent={live ? "var(--green)" : "var(--ink-dim)"}>
        {live ? "Live prices" : "Prices offline"} · {venues.join(", ")}
      </Chip>
      <Chip icon={<PaperIcon />} accent="var(--ink-dim)">
        Paper money — no real trades are placed
      </Chip>
    </div>
  );
}

function Chip({
  children,
  icon,
  accent,
}: {
  children: React.ReactNode;
  icon: React.ReactNode;
  accent: string;
}) {
  return (
    <span
      style={{
        display: "inline-flex",
        alignItems: "center",
        gap: 7,
        fontSize: 11.5,
        color: "var(--ink-muted)",
        border: "1px solid var(--rule)",
        padding: "4px 10px",
        whiteSpace: "nowrap",
      }}
    >
      <span style={{ color: accent, display: "flex" }}>{icon}</span>
      {children}
    </span>
  );
}

function AgentIcon() {
  return (
    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
      <rect x="1.5" y="3" width="9" height="7" stroke="currentColor" strokeWidth="1.1" />
      <path d="M6 1v2" stroke="currentColor" strokeWidth="1.1" />
      <circle cx="4.3" cy="6.4" r="0.75" fill="currentColor" />
      <circle cx="7.7" cy="6.4" r="0.75" fill="currentColor" />
    </svg>
  );
}

function PulseIcon({ live }: { live: boolean }) {
  return (
    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
      <path
        d={live ? "M0.5 6.5 H3 L4.4 2.5 L6.6 9.5 L8 6.5 H11.5" : "M0.5 6.5 H11.5"}
        stroke="currentColor"
        strokeWidth="1.1"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function PaperIcon() {
  return (
    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
      <rect x="2" y="1.5" width="8" height="9" stroke="currentColor" strokeWidth="1.1" />
      <path d="M4 4.5h4M4 6.5h4M4 8.5h2.5" stroke="currentColor" strokeWidth="1" strokeLinecap="round" />
    </svg>
  );
}
