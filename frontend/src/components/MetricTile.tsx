/** A single headline number with its label and an optional secondary line. */

interface Props {
  label: string;
  value: string;
  detail?: string;
  color?: string;
  borderRight?: boolean;
}

export function MetricTile({ label, value, detail, color, borderRight = true }: Props) {
  return (
    <div
      style={{
        padding: "16px 20px",
        borderRight: borderRight ? "1px solid var(--rule-soft)" : undefined,
        minWidth: 0,
      }}
    >
      <div className="label">{label}</div>
      {detail && (
        <div style={{ fontSize: 14, fontWeight: 600, marginTop: 6, color: "var(--ink-dim)" }}>{detail}</div>
      )}
      <div className="num" style={{ fontSize: 20, marginTop: detail ? 3 : 8, color: color ?? "var(--ink)" }}>
        {value}
      </div>
    </div>
  );
}
