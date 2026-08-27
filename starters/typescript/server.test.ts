/**
 * The starter has to reproduce the arena's signature scheme exactly.
 *
 * Checked against schemas/fixtures/webhook_signature.json, which is generated
 * from the Go signer that actually sends the requests. A starter that has
 * quietly drifted is worse than no starter at all: it fails at the one moment
 * its author cannot debug it, with a 401 and nothing else to go on.
 */

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import { createHmac } from "node:crypto";
import { describe, expect, it } from "vitest";
import { authentic, decide, signingSecret } from "./server";

const here = dirname(fileURLToPath(import.meta.url));
const fixture = JSON.parse(
  readFileSync(join(here, "..", "..", "schemas", "fixtures", "webhook_signature.json"), "utf8"),
) as {
  api_key: string;
  signing_secret: string;
  timestamp: string;
  body: string;
  signature: string;
};

/** Re-sign the fixture body with a current timestamp, as the arena would. */
function signNow(body: string, apiKey: string): { timestamp: string; signature: string } {
  const timestamp = String(Math.floor(Date.now() / 1000));
  const signature = createHmac("sha256", signingSecret(apiKey))
    .update(timestamp)
    .update(".")
    .update(Buffer.from(body))
    .digest("hex");
  return { timestamp, signature };
}

describe("the TypeScript starter's signature handling", () => {
  it("derives the signing secret the way the arena does", () => {
    expect(signingSecret(fixture.api_key)).toBe(fixture.signing_secret);
  });

  it("accepts a genuine, fresh request", () => {
    const { timestamp, signature } = signNow(fixture.body, fixture.api_key);
    expect(authentic(Buffer.from(fixture.body), timestamp, signature, fixture.api_key)).toBe(true);
  });

  it("refuses a request whose body was altered in transit", () => {
    const { timestamp, signature } = signNow(fixture.body, fixture.api_key);
    const tampered = Buffer.from(fixture.body.replace("\"tick\":3", "\"tick\":9"));
    expect(authentic(tampered, timestamp, signature, fixture.api_key)).toBe(false);
  });

  it("refuses a replayed request, however valid its signature", () => {
    // The fixture's own timestamp is fixed in the past. Its signature is
    // genuine, and it must still be refused.
    expect(
      authentic(Buffer.from(fixture.body), fixture.timestamp, fixture.signature, fixture.api_key),
    ).toBe(false);
  });

  it("refuses a signature made with somebody else's key", () => {
    const { timestamp, signature } = signNow(fixture.body, "ata_some_other_key");
    expect(authentic(Buffer.from(fixture.body), timestamp, signature, fixture.api_key)).toBe(false);
  });

  it("refuses a request with no signature at all", () => {
    expect(authentic(Buffer.from(fixture.body), "", "", fixture.api_key)).toBe(false);
    expect(authentic(Buffer.from(fixture.body), "1735689600", "", fixture.api_key)).toBe(false);
  });

  it("refuses everything when no API key is configured", () => {
    // Otherwise an unconfigured server is an open one.
    const { timestamp, signature } = signNow(fixture.body, fixture.api_key);
    expect(authentic(Buffer.from(fixture.body), timestamp, signature, "")).toBe(false);
  });

  it("does not throw on a signature of the wrong length", () => {
    // timingSafeEqual throws on a length mismatch, which would turn a probe
    // into a crash.
    expect(() =>
      authentic(Buffer.from(fixture.body), "1735689600", "abc", fixture.api_key),
    ).not.toThrow();
  });
});

describe("the starter's example strategy", () => {
  it("holds when there is nothing to go on", () => {
    const decision = decide({}) as { actions: { type: string }[] };
    expect(decision.actions[0]!.type).toBe("hold");
  });

  it("buys when the fast average is above the slow one", () => {
    const decision = decide({
      quotes: [{ symbol: "BTC-USD", bid: 99, ask: 100, last: 100 }],
      technicals: [["BTC-USD", { sma_fast: 110, sma_slow: 100 }]],
      portfolio: { cash: 10_000, positions: [] },
      risk_limits: { allowed_symbols: ["BTC-USD"], max_order_notional: 5_000 },
    }) as { actions: { type: string; side?: string; qty?: number }[] };

    expect(decision.actions[0]!.type).toBe("place_order");
    expect(decision.actions[0]!.side).toBe("buy");
    // Sized to the smaller of available cash and the per-order cap.
    expect(decision.actions[0]!.qty).toBeCloseTo(50, 6);
  });

  it("sells what it holds when the trend ends", () => {
    const decision = decide({
      quotes: [{ symbol: "BTC-USD", bid: 99, ask: 100, last: 100 }],
      technicals: [["BTC-USD", { sma_fast: 90, sma_slow: 100 }]],
      portfolio: { cash: 0, positions: [{ symbol: "BTC-USD", qty: 2 }] },
      risk_limits: { allowed_symbols: ["BTC-USD"], max_order_notional: 5_000 },
    }) as { actions: { side?: string; qty?: number }[] };

    expect(decision.actions[0]!.side).toBe("sell");
    expect(decision.actions[0]!.qty).toBe(2);
  });

  it("waits rather than acting on a half-formed indicator", () => {
    const decision = decide({
      quotes: [{ symbol: "BTC-USD", bid: 99, ask: 100, last: 100 }],
      technicals: [["BTC-USD", { sma_fast: null, sma_slow: 100 }]],
      risk_limits: { allowed_symbols: ["BTC-USD"] },
    }) as { actions: { type: string }[] };
    expect(decision.actions[0]!.type).toBe("hold");
  });
});
