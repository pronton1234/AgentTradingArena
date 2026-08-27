/**
 * Number and time formatting.
 *
 * Kept in one place because consistency here is most of what makes a dense
 * numeric interface readable: a price shown to two decimals in one panel and
 * four in the next reads as two different prices.
 */

/** Price formatting that adapts to magnitude — $79,142.13 but $0.1650. */
export function price(value: number, decimals?: number): string {
  if (!Number.isFinite(value)) return "—";
  const places =
    decimals ??
    (Math.abs(value) >= 1000 ? 2 : Math.abs(value) >= 1 ? 2 : Math.abs(value) >= 0.01 ? 4 : 6);
  return value.toLocaleString("en-US", {
    minimumFractionDigits: places,
    maximumFractionDigits: places,
  });
}

export function money(value: number, decimals = 2): string {
  if (!Number.isFinite(value)) return "—";
  const sign = value < 0 ? "−" : "";
  return `${sign}$${Math.abs(value).toLocaleString("en-US", {
    minimumFractionDigits: decimals,
    maximumFractionDigits: decimals,
  })}`;
}

export function compactMoney(value: number): string {
  if (!Number.isFinite(value)) return "—";
  const sign = value < 0 ? "−" : "";
  const abs = Math.abs(value);
  if (abs >= 1_000_000) return `${sign}$${(abs / 1_000_000).toFixed(2)}M`;
  if (abs >= 1_000) return `${sign}$${(abs / 1_000).toFixed(1)}k`;
  return `${sign}$${abs.toFixed(0)}`;
}

/** A fraction as a percentage. Always signed when `signed`, since a return of
 *  "4.82%" and "+4.82%" carry different information at a glance. */
export function percent(fraction: number, decimals = 2, signed = false): string {
  if (!Number.isFinite(fraction)) return "—";
  const value = fraction * 100;
  const sign = signed && value > 0 ? "+" : value < 0 ? "−" : "";
  return `${sign}${Math.abs(value).toFixed(decimals)}%`;
}

export function qty(value: number): string {
  if (!Number.isFinite(value)) return "—";
  const abs = Math.abs(value);
  const places = abs >= 1000 ? 2 : abs >= 1 ? 4 : 6;
  return value.toFixed(places);
}

/** Nanoseconds since epoch — the platform's only time unit — to a Date. */
export function fromNanos(ns: number): Date {
  return new Date(ns / 1_000_000);
}

export function clockTime(ns: number): string {
  return fromNanos(ns).toLocaleTimeString("en-US", {
    hour12: false,
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

export function shortDate(ns: number): string {
  return fromNanos(ns).toLocaleDateString("en-CA");
}

export function relativeTime(ns: number): string {
  const seconds = Math.max(0, (Date.now() - ns / 1_000_000) / 1000);
  if (seconds < 60) return `${Math.floor(seconds)}s ago`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h ago`;
  return `${Math.floor(seconds / 86400)}d ago`;
}

export function latency(ms: number): string {
  if (!Number.isFinite(ms)) return "—";
  return ms >= 1000 ? `${(ms / 1000).toFixed(2)}s` : `${Math.round(ms)}ms`;
}

/** Colour for a signed value: green up, red down, muted flat. */
export function signColor(value: number): string {
  if (value > 0) return "var(--green)";
  if (value < 0) return "var(--red)";
  return "var(--ink-dim)";
}

/**
 * An event contract's price, which is a probability rather than a price.
 *
 * Kalshi quotes in dollars per contract, so 0.21 means twenty-one cents and
 * also a twenty-one percent chance — they are the same number. Showing "0.21"
 * on the axis makes it look like a cheap stock; showing "21%" says what the
 * market actually believes, which is the only reason anybody reads this chart.
 */
export function probability(value: number, decimals?: number): string {
  if (!Number.isFinite(value)) return "—";
  // The caller's decimal hint is chosen for prices, where four places is
  // reasonable — "22.0000%" is not. A probability is worth at most one.
  const places = Math.min(decimals ?? 1, 1);
  return `${(value * 100).toFixed(places)}%`;
}

/** The right formatter for an asset class. */
export function quoteFormatter(assetClass?: string): (v: number, d?: number) => string {
  return assetClass === "event" ? probability : price;
}

/**
 * A large count at a glance: 3.9M rather than 3,889,384.
 *
 * For volumes and open interest, where the magnitude is the information and
 * the last five digits are noise.
 */
export function compact(value: number): string {
  if (!Number.isFinite(value)) return "—";
  const abs = Math.abs(value);
  if (abs >= 1e9) return `${(value / 1e9).toFixed(1)}B`;
  if (abs >= 1e6) return `${(value / 1e6).toFixed(1)}M`;
  if (abs >= 1e3) return `${(value / 1e3).toFixed(1)}K`;
  return value.toFixed(2);
}
