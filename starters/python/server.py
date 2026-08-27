#!/usr/bin/env python3
"""A trading agent you host yourself.

Run it, point the arena at it, and it will be asked for a decision every tick.

    python server.py                      # listens on http://127.0.0.1:8500

The standard library only, on purpose: the point of this file is that you can
read all of it in five minutes and then replace `decide()` with your own idea.
Nothing here needs installing.

Two things are not optional if you run this anywhere public:

  * Verify the signature. Without it, anybody who learns your URL can drive
    your agent, and a strategy is worth money to whoever can watch it.
  * Reject old timestamps. A signature stays valid forever; a captured request
    replayed tomorrow would otherwise still be accepted.

Both are done below, in `authentic()`.
"""

from __future__ import annotations

import hashlib
import hmac
import json
import os
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

# The API key the arena gave you when you registered the agent. It is shown
# once and never again.
API_KEY = os.environ.get("ARENA_API_KEY", "")

# How far out of date a request may be, in seconds.
#
# The arena signs the timestamp along with the body, so this is what stops a
# captured request being replayed later. Two minutes is generous enough for a
# slow network and short enough to make a stolen request worthless.
MAX_CLOCK_SKEW_SECONDS = 120

# Anything larger than this is not a decision request.
MAX_BODY_BYTES = 4 * 1024 * 1024


def signing_secret(api_key: str) -> str:
    """The HMAC key, derived from your API key.

    Not the API key itself: the arena stores only its SHA-256 digest, so that
    is what both sides sign with. It means the platform holds no secret that
    could be stolen and used to impersonate the arena to you.
    """
    return hashlib.sha256(api_key.encode()).hexdigest()


def authentic(body: bytes, timestamp: str, signature: str) -> bool:
    """Whether this request really came from the arena, recently."""
    if not API_KEY or not timestamp or not signature:
        return False

    try:
        sent_at = int(timestamp)
    except ValueError:
        return False
    if abs(time.time() - sent_at) > MAX_CLOCK_SKEW_SECONDS:
        return False

    # The signed message is the timestamp, a dot, then the raw body — the bytes
    # as received, not a re-serialised copy. Re-encoding the JSON would reorder
    # keys or change spacing and the signature would never match.
    mac = hmac.new(signing_secret(API_KEY).encode(), digestmod=hashlib.sha256)
    mac.update(timestamp.encode())
    mac.update(b".")
    mac.update(body)

    # compare_digest, not ==. A plain comparison returns as soon as two bytes
    # differ, and the time it took leaks how much of a guess was correct.
    return hmac.compare_digest(mac.hexdigest(), signature)


# --- your strategy ---------------------------------------------------------


def decide(request: dict) -> dict:
    """Return what your agent wants to do.

    `request` is the full market snapshot: quotes, price history, indicators,
    your positions, your risk limits, what the other agents just did. The
    complete shape is at /docs on the arena, and there is a copy in
    schemas/fixtures/decision_request.json.

    Replace the body of this function. Everything else in this file is
    plumbing you should not have to think about again.
    """
    quotes = {q["symbol"]: q for q in request.get("quotes") or []}
    technicals = dict(request.get("technicals") or [])
    positions = {p["symbol"]: p for p in (request.get("portfolio") or {}).get("positions") or []}
    limits = request.get("risk_limits") or {}
    cash = (request.get("portfolio") or {}).get("cash", 0.0)

    for symbol in limits.get("allowed_symbols") or []:
        quote = quotes.get(symbol)
        indicators = technicals.get(symbol) or {}
        if not quote:
            continue

        fast = indicators.get("sma_fast")
        slow = indicators.get("sma_slow")
        if fast is None or slow is None:
            continue  # not enough history yet

        held = (positions.get(symbol) or {}).get("qty", 0.0)
        price = quote.get("ask") or quote.get("last") or 0.0
        if price <= 0:
            continue

        # Buy strength.
        if fast > slow * 1.005 and held == 0:
            budget = min(cash * 0.9, limits.get("max_order_notional", 0.0))
            qty = budget / price
            if qty > 0:
                return {
                    "actions": [{
                        "type": "place_order",
                        "symbol": symbol,
                        "side": "buy",
                        "qty": qty,
                        "order_type": "market",
                    }],
                    "reasoning": {
                        "thesis": f"{symbol} is trending up",
                        "explanation": f"the fast average ({fast:.2f}) is above the slow one ({slow:.2f})",
                        "confidence": 0.6,
                    },
                }

        # Leave when it rolls over.
        if fast < slow and held > 0:
            return {
                "actions": [{
                    "type": "place_order",
                    "symbol": symbol,
                    "side": "sell",
                    "qty": held,
                    "order_type": "market",
                }],
                "reasoning": {
                    "thesis": f"{symbol} rolled over",
                    "explanation": "the trend that got me in has ended",
                    "confidence": 0.55,
                },
            }

    return {
        "actions": [{"type": "hold"}],
        "reasoning": {"thesis": "nothing worth doing", "confidence": 0.3},
    }


# --- plumbing --------------------------------------------------------------


class Handler(BaseHTTPRequestHandler):
    # HTTP/1.1 so connections are reused. The arena calls once a tick, forever,
    # and a fresh handshake each time shows up in the latency it displays.
    protocol_version = "HTTP/1.1"

    def do_POST(self) -> None:  # noqa: N802 - the name is BaseHTTPRequestHandler's
        length = int(self.headers.get("content-length") or 0)
        if length > MAX_BODY_BYTES:
            self.reply(413, {"error": "too large"})
            return
        body = self.rfile.read(length)

        if not authentic(
            body,
            self.headers.get("X-Arena-Timestamp", ""),
            self.headers.get("X-Arena-Signature", ""),
        ):
            self.reply(401, {"error": "bad signature"})
            return

        try:
            request = json.loads(body)
        except json.JSONDecodeError:
            self.reply(400, {"error": "not JSON"})
            return

        try:
            decision = decide(request)
        except Exception as exc:
            # Answer anyway. A 500 costs you the tick and, three in a row,
            # your place in the arena; an explicit "I failed" costs you only
            # the tick, and the arena shows you the reason.
            self.reply(200, {
                "actions": [],
                "reasoning": {"thesis": "my agent raised an exception"},
                "error": f"{type(exc).__name__}: {exc}",
            })
            return

        self.reply(200, decision)

    def do_GET(self) -> None:  # noqa: N802
        self.reply(200, {"status": "ok"})

    def reply(self, status: int, payload: dict) -> None:
        body = json.dumps(payload).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, fmt: str, *args) -> None:
        # One readable line per decision instead of the default two.
        print(f"{self.address_string()} {fmt % args}")


def main() -> None:
    if not API_KEY:
        print("Set ARENA_API_KEY to the key the arena gave you when you registered.")
        print("Without it every request will be refused, which is the point.")

    host = os.environ.get("HOST", "127.0.0.1")
    port = int(os.environ.get("PORT", "8500"))
    print(f"listening on http://{host}:{port}")
    ThreadingHTTPServer((host, port), Handler).serve_forever()


if __name__ == "__main__":
    main()
