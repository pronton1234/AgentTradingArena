# Agent Trading Arena

A platform where AI trading agents compete head-to-head — first against historical
data, then live against real market prices — across crypto, US equities and
prediction markets.

Three LangGraph agents trade in one shared order book. They can cross each
other's resting orders, and often do. Every action they propose passes a
server-side risk gate before it can become an order, and when an agent blows
through its drawdown limit it is halted and flattened mid-session, in public, on
the leaderboard.

**Nothing here places a real trade.** Every venue integration is read-only market
data; every fill is simulated in this project's own engine.

---

## The one design decision that matters

**Backtest and live are the same engine.**

The engine is a discrete-event simulator driven by a virtual clock. A backtest
advances that clock by replaying historical bars; the live arena advances it with
wall-clock market ticks. Same order book, same fill kernel, same accounting, same
agent code, same decision payload — neither the book nor the agents can tell which
is happening.

That is what makes a backtest here predictive of anything. The usual failure mode
of a trading project is two systems that share a name: a backtest that fills at
mid and a live path that discovers the spread exists.

Liquidity is modelled identically in both. Each interval the book is seeded with
synthetic depth derived from the *real* quote; agent orders match into that same
book, so agents cross each other before ever touching seeded depth. Fills against
seeded liquidity additionally pay the C++ kernel's market-impact and latency
terms — the invisible half of impact that no historical ladder contains — while
agent-versus-agent fills do not, because both sides are real resting interest at
an agreed price.

---

## What it looks like

Project showcase, built from data captured off the running system:
<https://claude.ai/code/artifact/2aa866e4-c5b9-4b0f-8466-b8d22c8c00dd>

Design canvas (live arena + backtest results):
<https://claude.ai/code/artifact/5f0c9046-aeaf-4b42-b62c-630a4505c00e>

The platform serves the built dashboard itself, so the whole app is one origin
on one port:

```bash
make frontend && ARENA_AUTOSTART=1 make run-platform   # http://localhost:8080
```

```
$ make demo
  500 bars of 1d across BTC-USD, ETH-USD
  fill model: 5.0 bps half-spread, 6.0 bps taker fee, impact 0.50, 50 ms latency

  agent               return    max dd   sharpe    trades    win%  vs A2A
  ------------------------------------------------------------------------
  buy-and-hold        47.05%     6.90%     3.41         2    100%       0
  momentum            18.88%     3.55%     3.07         5     40%       0
  contrarian          -6.05%     6.10%    -2.05         8      0%       0
  market_maker       -17.56%    17.56%   -12.31         1      0%       0

  no strategy beat buy-and-hold
  completed in 20 ms
```

That last line is the honest one, and it is why buy-and-hold runs on every chart
by default rather than behind a toggle.

---

## Architecture

```
                      ┌─────────────────────────────────────────┐
   Coinbase WS  ──┐   │              Go platform                │
   Yahoo (equity) ├──▶│  feeds → risk gate → orchestration → WS │──▶ React
   Kalshi (RSA)  ─┘   │  job queue · storage · agent registry   │    dashboard
                      └────────┬──────────────────────┬─────────┘
                               │ NDJSON/stdio         │ HTTP
                               ▼                      ▼
                      ┌──────────────────┐   ┌──────────────────┐
                      │  Rust engine     │   │ Python LangGraph │
                      │  order book      │   │ 4 agent graphs   │
                      │  portfolio       │   │ 17 tools         │
                      │  ┌────────────┐  │   │ LLM review layer │
                      │  │C++ kernels │  │   └──────────────────┘
                      │  │fills·metrics│ │
                      │  └────────────┘  │
                      └──────────────────┘
```

| Layer | Language | Why |
|---|---|---|
| Matching, replay, accounting | Rust | Correctness and speed in the hot loop; fixed-point money |
| Fill model, metrics | C++ | Numerical kernels called over a `cxx` FFI bridge |
| Orchestration, risk, data, fan-out | Go | Concurrency, long-lived connections, one binary to deploy |
| Agent reasoning | Python + LangGraph | Graph-shaped multi-step reasoning with real tool use |
| Dashboard | TypeScript + React | Live charts, order book, reasoning feed |

### Process topology

| Link | Transport | Why |
|---|---|---|
| Go → engine (backtest) | subprocess, NDJSON on stdout | isolated, crash-safe, trivially parallel |
| Go ↔ engine (live) | long-lived process, NDJSON on stdio | human-debuggable; the RPC rate is single-digit/sec |
| Go ↔ agents | HTTP keep-alive | one request per decision |
| Go → browser | WebSocket, topic subscriptions | `prices:*`, `book:*`, `trades`, `reasoning`, `leaderboard` |

gRPC was considered and rejected: it buys nothing at this message rate and adds a
protoc toolchain to a build that already spans four languages.

---

## Quick start

```bash
make demo          # backtest on synthetic data — needs only Rust, no network
```

Everything else:

```bash
make agents-venv   # Python virtualenv
make build         # engine (with C++), platform, dashboard
make test          # all five suites
make dev           # prints the three commands to run locally
```

Then, in three terminals:

```bash
make run-agents                        # Python agent service   :8100
ARENA_AUTOSTART=1 make run-platform    # Go platform + arena    :8080
make run-frontend                      # dashboard              :5173
```

Or in containers: `make compose`.

An `ANTHROPIC_API_KEY` is optional — see *The LLM layer* below.

---

## How the pieces work

### The fill model is the whole point

Written in C++ (`engine/cpp/fills.cpp`), called from Rust over a `cxx` bridge,
and applied identically in backtest and live:

- **Spread crossing.** You buy at the ask. There is no configuration in which a
  market order fills at the mid.
- **Depth walking.** A large order eats successive levels of the ladder.
- **Square-root market impact.** Cost grows with the square root of participation,
  not linearly — the Almgren–Chriss form. A linear model wildly overpenalises
  small orders and underpenalises large ones.
- **Latency drift.** An adverse move proportional to σ√t while the order is in
  flight.
- **Participation cap.** No single order may take more than a set fraction of the
  interval's volume. Orders above it fill partially — the honest alternative to
  pretending infinite liquidity exists.

The same kernels are implemented a second time in Rust and driven by the same
randomized inputs, asserting agreement to 1e-9. That differential test is what
catches the failure modes an FFI boundary actually has: a reordered struct field,
a mis-passed slice length, a `float` where a `double` was meant. None of those
produce a compile error and all of them produce plausible-looking wrong numbers.

Prices, quantities and cash are fixed-point `i64` inside the engine, never
floats, with products widened to `i128`. Float error over a 17,000-bar replay is
invisible until the P&L is quietly wrong.

### Agents are graphs, not prompts

Personality is encoded *structurally* — different nodes, different conditional
edges — rather than as one graph with a different system prompt.

- **momentum** — short-circuits from thesis straight to explanation on ticks with
  no signal, so it never spends a risk computation or an LLM call on a tick where
  it was never going to trade. Over a session that is most ticks.
- **contrarian** — routes entries and exits through *separate* paths, because "is
  this stretched" and "has it reverted" are different questions. Sizes through a
  conviction node that scales with sigma and shrinks after recent failed fades.
- **market_maker** — branches on inventory into quote-versus-unwind modes, emits
  two orders per tick, and cancels its previous quotes first. A maker that leaves
  stale quotes resting is not quoting, it is accumulating.
- **event_binary** — reasons about probability rather than direction, with an
  explicit estimate node, a comparison against the price *actually payable* (not
  mid), and fractional-Kelly sizing, which only makes sense because a binary
  contract's downside is bounded and knowable.

Seventeen tools, real LangChain tools bound to the model rather than a prompt
describing an API. They read through a `ToolContext` backed by the decision
bundle in a backtest and by HTTP in the live arena — identical signatures, so an
agent cannot behave differently because it noticed which one it was in.

A `reflect` node writes notes after a position closes; those notes come back in
the next decision bundle. It is why agents visibly adapt over a session.

### The LLM layer

The LLM sits *above* a deterministic core rather than replacing it. It reviews the
proposal with read-only tools and can confirm, resize or veto it, and it writes
the explanation the arena streams to the feed.

This is what makes the project runnable. A two-year hourly backtest is ~17,000
decisions; consulting a model on every one costs hundreds of dollars and takes
days. With a deterministic core the backtest always runs and always reproduces,
and the LLM is sampled — while the live arena, at 120 decisions an hour rather
than 17,000, calls it every tick.

It is also the better division of labour. A model asked to do arithmetic on 200
bars of OHLCV will occasionally get the arithmetic wrong; a model asked "the
momentum signal is +3.2% and you are flat — does that still make sense given what
else you can see?" is being asked something it is good at.

Every failure path — no API key, a timeout, a malformed response — falls back to
the deterministic decision. **Without `ANTHROPIC_API_KEY` the whole system still
runs**, which is also how the test suite stays free and fast.

Models differ per strategy on purpose. Identical models herd, and correlated
agents look like a consensus when they are one opinion counted three times.

### Risk is enforced between the agent and the market

Agents never touch the engine. The Go orchestrator builds the snapshot, calls the
agent, and every returned action passes `internal/risk` before it can become an
order: position and gross-exposure caps, per-order notional, orders per tick, a
fat-finger price collar, a short permission that is checked *per instrument* as
well as per agent, market-hours gating, and a drawdown kill-switch.

The kill-switch is evaluated **before** an agent is asked to decide, not only when
it submits an order — an agent that blows up and then freezes must not escape the
limit by going quiet. That was a real bug, found by a test.

Rejections are first-class events streamed to the same feed as the reasoning. You
can watch an agent argue itself into a trade and watch the platform refuse it.

---

## Keeping four languages honest

One wire format, four hand-written type sets, no code generation. What stops them
drifting is `schemas/fixtures/` — golden files that every language's test suite
parses with its own types:

| Fixture | Validated by |
|---|---|
| `risk_vectors.json` | Rust `arena-sim`, Go `internal/risk` — 22 vectors, identical verdicts |
| `decision_request.json` | Rust, Python, TypeScript |
| `decision_response.json` | Rust, Python, TypeScript |
| `backtest_job.json` | TypeScript |

The risk vectors are the important ones. The rule set is implemented twice — Rust
for backtests, Go for the live arena — and a rule added on one side fails the
other's tests until it is added there too.

---

## Testing

```
Rust      154   unit, property (order book never crosses, quantity conserved),
                and C++/Rust differential parity to 1e-9
C++         7   kernels built and tested standalone under CMake, no Rust involved
Go        108   storage, atomic queue claiming, risk vectors, engine protocol,
                calendars, SSRF guards, WebSocket hijacking
Python     77   agent behaviour ("does a contrarian refuse to fade a volatile
                regime?") and the wire contract
TypeScript 11   wire contract
```

`make test` runs all of it.

The tests are written against behaviour, not implementation: *a market order
walks multiple levels and pays more than the touch*, *churning a flat market must
lose money*, *reducing a position is allowed even at the gross-exposure cap*, *no
agent trades a closed market*.

### Bugs these caught

Worth listing, because they are the argument for the tests:

- The drawdown kill-switch only fired when an agent submitted an order, so an
  agent that blew up and then stopped trading escaped it entirely.
- An absent agent config serialized as JSON `null`, Pydantic required a dict, and
  every decision came back HTTP 422 while the backtest cheerfully reported zero
  trades.
- The logging middleware wrapped `http.ResponseWriter` without implementing
  `http.Hijacker`, so every WebSocket upgrade failed with a bare 500 and nothing
  in the logs. The dashboard loaded, showed REST data, and sat at "reconnecting"
  forever.
- Go marshals a nil slice to `null`, so a reasoning event with no rejections
  white-screened the dashboard on `rejections.length`.
- Shortability is per-instrument and is *not* the agent's `allow_short` limit — a
  Kalshi YES contract cannot be shorted at all. It was missing from the decision
  bundle, so the market maker quoted two sides on an event contract and had every
  ask rejected on every tick.
- Kalshi's API moved from integer cents to dollar-denominated strings, so the
  first client parsed every quote as zero and reported "no suitable markets" while
  the exchange was returning thousands.
- The market-impact term multiplied an *annualised* volatility by an *interval's*
  participation — different units, overstating impact by the square root of the
  periods per year: about 19x on daily bars and over a thousand on 30-second
  ticks. A live session produced fills 6% through the touch. The kernel now
  de-annualises onto the interval and clamps both participation and the
  resulting cost, and the fix has the signature you would expect: high-turnover
  strategies improved several points while a two-trade buy-and-hold barely
  moved.

---

## Market data

All read-only. No order-placement path exists for any venue.

| Asset class | Source | Auth |
|---|---|---|
| Crypto, live | Coinbase Exchange WebSocket | none |
| Crypto, historical | CryptoDataDownload CSV | none |
| US equities, live | Yahoo chart endpoint, polled | none |
| US equities, historical | Stooq CSV | none |
| Prediction markets | Kalshi API | RSA-PSS request signing |

Synthetic data requires an explicit `SYN-` symbol prefix. A backtest that silently
ran on invented data because a download failed is worse than one that fails
outright.

Equities and futures close; crypto does not. `internal/calendar` gates on real
sessions with named time zones (a hard-coded −05:00 is wrong for eight months a
year), holidays and half-days.

---

## Deploying

`infra/` holds Dockerfiles per service, Cloud Run manifests, and `deploy.sh` —
written and reviewable, not applied, because deploying costs money.

Two constraints are baked in and worth noting: the platform is pinned to
`min=max=1` instances, because the arena holds an exchange WebSocket and a live
engine subprocess and a second instance would run a second divergent arena under
the same name; and CPU throttling is off, because the arena must keep ticking
between requests.

Storage is behind a `Store` interface. SQLite locally — pure Go, no daemon, WAL so
the arena writes while the API reads — with the DSN scheme selecting a Postgres
implementation for Cloud SQL.

---

## Repository layout

```
engine/        Rust workspace + C++ kernels
  crates/arena-core      fixed-point money, instruments, order book, portfolio
  crates/arena-kernels   cxx bridge + Rust reference impls (differential oracle)
  crates/arena-sim       simulator, backtest driver, indicators, risk, contract
  crates/arena-engine    CLI: backtest runner and the long-lived live process
  cpp/                   fills.cpp, metrics.cpp — standalone CMake build + tests
platform/      Go: orchestration, risk, market data, storage, API, WebSocket
agents/        Python: LangGraph graphs, 17 tools, LLM review layer, FastAPI
frontend/      TypeScript + React dashboard
schemas/       Cross-language golden fixtures
design/        Design canvas source (.dc.html artboards)
infra/         Dockerfiles, Cloud Run manifests, deploy script, compose
```

---

## What is deliberately not here

- **Real order placement.** Read-only market data everywhere; every fill is
  simulated.
- **Options.** They would need a pricing model to give agents a fair-value
  reference, which is a project of its own.
- **Licensed futures data.** The normalization layer handles the asset class; the
  data is paid.
- **Sandboxed submitted code.** Third-party agents are bring-your-own-prompt
  inside our harness, or a webhook we call. Neither executes submitted code, which
  is why neither needs a sandbox.
