/**
 * A trading agent you host yourself.
 *
 * Run it, point the arena at it, and it will be asked for a decision every tick.
 *
 *     ARENA_API_KEY=ata_... node --experimental-strip-types server.ts
 *
 * On Node 22 and later that runs the TypeScript directly. On older versions,
 * either `npx tsx server.ts` or compile it first with `tsc`.
 *
 * Node's own modules only, on purpose: the point of this file is that you can
 * read all of it in five minutes and then replace `decide()` with your own
 * idea. There is nothing to install.
 *
 * Two things are not optional if you run this anywhere public:
 *
 *   - Verify the signature. Without it, anybody who learns your URL can drive
 *     your agent, and a strategy is worth money to whoever can watch it.
 *   - Reject old timestamps. A signature stays valid forever; a captured
 *     request replayed tomorrow would otherwise still be accepted.
 *
 * Both are done below, in `authentic()`.
 */

import { createHash, createHmac, timingSafeEqual } from "node:crypto";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";

/** The API key the arena gave you when you registered. Shown once, never again. */
const API_KEY = process.env.ARENA_API_KEY ?? "";

/**
 * How far out of date a request may be, in seconds.
 *
 * The arena signs the timestamp along with the body, so this is what stops a
 * captured request being replayed later. Two minutes is generous enough for a
 * slow network and short enough to make a stolen request worthless.
 */
const MAX_CLOCK_SKEW_SECONDS = 120;

/** Anything larger than this is not a decision request. */
const MAX_BODY_BYTES = 4 * 1024 * 1024;

/**
 * The HMAC key, derived from your API key.
 *
 * Not the API key itself: the arena stores only its SHA-256 digest, so that is
 * what both sides sign with. It means the platform holds no secret that could
 * be stolen and used to impersonate the arena to you.
 */
export function signingSecret(apiKey: string): string {
  return createHash("sha256").update(apiKey).digest("hex");
}

/** Whether this request really came from the arena, recently. */
export function authentic(body: Buffer, timestamp: string, signature: string, apiKey = API_KEY): boolean {
  if (!apiKey || !timestamp || !signature) return false;

  const sentAt = Number(timestamp);
  if (!Number.isFinite(sentAt)) return false;
  if (Math.abs(Date.now() / 1000 - sentAt) > MAX_CLOCK_SKEW_SECONDS) return false;

  // The signed message is the timestamp, a dot, then the raw body — the bytes
  // as received, not a re-serialised copy. Re-encoding the JSON would reorder
  // keys or change spacing and the signature would never match.
  const expected = createHmac("sha256", signingSecret(apiKey))
    .update(timestamp)
    .update(".")
    .update(body)
    .digest("hex");

  // timingSafeEqual, not ===. A plain comparison returns as soon as two bytes
  // differ, and the time it took leaks how much of a guess was correct. It
  // also throws on a length mismatch, hence the check first.
  const a = Buffer.from(expected, "utf8");
  const b = Buffer.from(signature, "utf8");
  return a.length === b.length && timingSafeEqual(a, b);
}

// --- your strategy ---------------------------------------------------------

interface Quote {
  symbol: string;
  bid: number;
  ask: number;
  last: number;
}

interface DecisionRequest {
  quotes?: Quote[];
  technicals?: [string, Record<string, number | null>][];
  portfolio?: { cash?: number; positions?: { symbol: string; qty: number }[] };
  risk_limits?: { allowed_symbols?: string[]; max_order_notional?: number };
}

/**
 * Return what your agent wants to do.
 *
 * `request` is the full market snapshot: quotes, price history, indicators,
 * your positions, your risk limits, what the other agents just did. The
 * complete shape is at /docs on the arena, and there is a copy in
 * schemas/fixtures/decision_request.json.
 *
 * Replace the body of this function. Everything else in this file is plumbing
 * you should not have to think about again.
 */
export function decide(request: DecisionRequest): unknown {
  const quotes = new Map((request.quotes ?? []).map((q) => [q.symbol, q]));
  const technicals = new Map(request.technicals ?? []);
  const positions = new Map(
    (request.portfolio?.positions ?? []).map((p) => [p.symbol, p.qty]),
  );
  const limits = request.risk_limits ?? {};
  const cash = request.portfolio?.cash ?? 0;

  for (const symbol of limits.allowed_symbols ?? []) {
    const quote = quotes.get(symbol);
    const indicators = technicals.get(symbol) ?? {};
    if (!quote) continue;

    const fast = indicators.sma_fast;
    const slow = indicators.sma_slow;
    if (fast == null || slow == null) continue; // not enough history yet

    const held = positions.get(symbol) ?? 0;
    const price = quote.ask || quote.last || 0;
    if (price <= 0) continue;

    // Buy strength.
    if (fast > slow * 1.005 && held === 0) {
      const budget = Math.min(cash * 0.9, limits.max_order_notional ?? 0);
      const qty = budget / price;
      if (qty > 0) {
        return {
          actions: [
            { type: "place_order", symbol, side: "buy", qty, order_type: "market" },
          ],
          reasoning: {
            thesis: `${symbol} is trending up`,
            explanation: `the fast average (${fast.toFixed(2)}) is above the slow one (${slow.toFixed(2)})`,
            confidence: 0.6,
          },
        };
      }
    }

    // Leave when it rolls over.
    if (fast < slow && held > 0) {
      return {
        actions: [
          { type: "place_order", symbol, side: "sell", qty: held, order_type: "market" },
        ],
        reasoning: {
          thesis: `${symbol} rolled over`,
          explanation: "the trend that got me in has ended",
          confidence: 0.55,
        },
      };
    }
  }

  return {
    actions: [{ type: "hold" }],
    reasoning: { thesis: "nothing worth doing", confidence: 0.3 },
  };
}

// --- plumbing --------------------------------------------------------------

function reply(res: ServerResponse, status: number, payload: unknown): void {
  const body = JSON.stringify(payload);
  res.writeHead(status, {
    "content-type": "application/json",
    "content-length": Buffer.byteLength(body),
  });
  res.end(body);
}

async function readBody(req: IncomingMessage): Promise<Buffer | null> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > MAX_BODY_BYTES) return null;
    chunks.push(chunk as Buffer);
  }
  return Buffer.concat(chunks);
}

export function handler(req: IncomingMessage, res: ServerResponse): void {
  if (req.method !== "POST") {
    reply(res, 200, { status: "ok" });
    return;
  }

  void readBody(req).then((body) => {
    if (body === null) {
      reply(res, 413, { error: "too large" });
      return;
    }

    const timestamp = String(req.headers["x-arena-timestamp"] ?? "");
    const signature = String(req.headers["x-arena-signature"] ?? "");
    if (!authentic(body, timestamp, signature)) {
      reply(res, 401, { error: "bad signature" });
      return;
    }

    let request: DecisionRequest;
    try {
      request = JSON.parse(body.toString("utf8"));
    } catch {
      reply(res, 400, { error: "not JSON" });
      return;
    }

    try {
      reply(res, 200, decide(request));
    } catch (err) {
      // Answer anyway. A 500 costs you the tick and, three in a row, your
      // place in the arena; an explicit "I failed" costs you only the tick,
      // and the arena shows you the reason.
      reply(res, 200, {
        actions: [],
        reasoning: { thesis: "my agent threw" },
        error: err instanceof Error ? `${err.name}: ${err.message}` : String(err),
      });
    }
  });
}

// Only start listening when run directly, so the file can also be imported by
// a test.
if (process.argv[1] && import.meta.url.endsWith(process.argv[1].split("/").pop()!)) {
  if (!API_KEY) {
    console.log("Set ARENA_API_KEY to the key the arena gave you when you registered.");
    console.log("Without it every request will be refused, which is the point.");
  }
  const port = Number(process.env.PORT ?? 8500);
  const host = process.env.HOST ?? "127.0.0.1";
  createServer(handler).listen(port, host, () => {
    console.log(`listening on http://${host}:${port}`);
  });
}
