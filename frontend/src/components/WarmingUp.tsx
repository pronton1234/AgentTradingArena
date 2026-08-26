/**
 * What is happening before anything happens.
 *
 * The first minutes of a live session look identical to a broken one: agents
 * present, prices moving, nobody trading. The difference is that their signals
 * need history — a 30-bar moving average needs 30 bars. Saying so, with a count
 * of how far along it is, turns a worrying silence into a visible process.
 */

interface Props {
  barsCollected: number;
  barsNeeded: number;
  /** The arena's tick, as the API reports it: "30s", "1m0s". */
  intervalLabel: string;
}

/** Seconds from a Go duration string, so the wait can be given as a time. */
function intervalSeconds(label: string): number {
  const minutes = /(\d+)m/.exec(label);
  const seconds = /(\d+(?:\.\d+)?)s/.exec(label);
  return (minutes ? Number(minutes[1]) * 60 : 0) + (seconds ? Number(seconds[1]) : 0);
}

function humanWait(totalSeconds: number): string {
  if (totalSeconds <= 0) return "shortly";
  if (totalSeconds < 90) return `about ${Math.round(totalSeconds)} seconds`;
  const minutes = Math.round(totalSeconds / 60);
  return `about ${minutes} minute${minutes === 1 ? "" : "s"}`;
}

export function WarmingUp({ barsCollected, barsNeeded, intervalLabel }: Props) {
  const fraction = Math.min(1, barsCollected / Math.max(1, barsNeeded));
  const remaining = Math.max(0, barsNeeded - barsCollected);
  // A count of intervals is arithmetic the reader has to do. A time is not.
  const wait = humanWait(remaining * intervalSeconds(intervalLabel));

  return (
    <div
      style={{
        padding: "14px 16px",
        background: "var(--ground-raised)",
        borderLeft: "2px solid var(--amber)",
      }}
    >
      <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 12 }}>
        <span style={{ fontSize: 13, fontWeight: 500 }}>Agents are watching, not trading yet</span>
        <span className="num" style={{ fontSize: 11, color: "var(--ink-dim)" }}>
          {barsCollected} / {barsNeeded}
        </span>
      </div>
      <div style={{ height: 3, background: "var(--rule)", marginTop: 10 }}>
        <div
          style={{
            width: `${fraction * 100}%`,
            height: 3,
            background: "var(--amber)",
            transition: "width 600ms ease",
          }}
        />
      </div>
      <div style={{ fontSize: 11.5, color: "var(--ink-dim)", marginTop: 9, lineHeight: 1.5 }}>
        Their signals average the last {barsNeeded} price readings, so they need that much history
        before the first one means anything — {wait} to go.
      </div>
    </div>
  );
}
