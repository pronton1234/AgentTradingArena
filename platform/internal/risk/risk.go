// Package risk implements the pre-trade risk gate for the live arena.
//
// The identical rules live in Rust at engine/crates/arena-sim/src/risk.rs,
// where they gate backtests. Two implementations of one rule set will drift
// unless something forces them not to, so both are tested against the shared
// golden vectors in schemas/fixtures/risk_vectors.json. Adding a rule means
// adding a vector, which fails the other language until it agrees.
//
// The division of labour is deliberate. The engine rejects for mechanical
// reasons — no liquidity, unknown instrument, a size that rounds to zero. This
// package rejects for policy reasons, and it runs on the platform side of the
// agent boundary. An agent can propose whatever it likes; it cannot talk its
// way past this.
package risk

import "fmt"

// Limits applied to one agent.
type Limits struct {
	MaxPositionNotional float64  `json:"max_position_notional"`
	MaxGrossExposure    float64  `json:"max_gross_exposure"`
	MaxOrderNotional    float64  `json:"max_order_notional"`
	MaxOrdersPerTick    uint32   `json:"max_orders_per_tick"`
	MaxDrawdownFrac     float64  `json:"max_drawdown_frac"`
	PriceCollarFrac     float64  `json:"price_collar_frac"`
	AllowShort          bool     `json:"allow_short"`
	AllowedSymbols      []string `json:"allowed_symbols"`
}

// DefaultLimits scales the limits to an agent's starting capital.
func DefaultLimits(startingCash float64, symbols []string) Limits {
	return Limits{
		MaxPositionNotional: startingCash * 0.5,
		MaxGrossExposure:    startingCash * 1.0,
		MaxOrderNotional:    startingCash * 0.25,
		MaxOrdersPerTick:    5,
		MaxDrawdownFrac:     0.35,
		PriceCollarFrac:     0.10,
		AllowShort:          true,
		AllowedSymbols:      symbols,
	}
}

// State is what a check needs to know about the agent right now.
type State struct {
	Equity float64 `json:"equity"`
	// Highest equity reached this session. Drawdown is measured from here, not
	// from the starting balance.
	PeakEquity     float64 `json:"peak_equity"`
	GrossExposure  float64 `json:"gross_exposure"`
	PositionQty    float64 `json:"position_qty"`
	OrdersThisTick uint32  `json:"orders_this_tick"`
	Halted         bool    `json:"halted"`
}

// Order is the proposal being checked.
type Order struct {
	Symbol string `json:"symbol"`
	Side   string `json:"side"`
	Qty    float64 `json:"qty"`
	// The touch on the side being taken, or mid for a limit order.
	ReferencePrice float64  `json:"reference_price"`
	MidPrice       float64  `json:"mid_price"`
	LimitPrice     *float64 `json:"limit_price"`
	MarketOpen     bool     `json:"market_open"`
}

// Outcome of a check.
type Verdict struct {
	// "allow", or a machine-readable rejection code.
	Code string `json:"verdict"`
	// A human sentence for the reasoning feed.
	Detail string `json:"detail"`
	// True when the agent should be stopped for the rest of the session.
	Halt bool `json:"halt"`
}

func (v Verdict) Allowed() bool { return v.Code == "allow" }

var allow = Verdict{Code: "allow"}

func reject(code, format string, args ...any) Verdict {
	return Verdict{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// CheckDrawdown evaluates the kill-switch independently of any order.
//
// This has to be callable on its own. An agent that blows up and then simply
// stops trading must still be halted and flattened; checking drawdown only when
// an order arrives would let the worst-behaved agents — the ones that freeze
// after a loss — escape the limit entirely.
func CheckDrawdown(l Limits, s State) (Verdict, bool) {
	if l.MaxDrawdownFrac <= 0 || s.PeakEquity <= 0 {
		return allow, false
	}
	dd := (s.PeakEquity - s.Equity) / s.PeakEquity
	if dd < l.MaxDrawdownFrac {
		return allow, false
	}
	return Verdict{
		Code: "max_drawdown",
		Detail: fmt.Sprintf(
			"drawdown %.1f%% reached the %.1f%% limit; agent halted",
			dd*100, l.MaxDrawdownFrac*100),
		Halt: true,
	}, true
}

// Check applies every rule, in a fixed order.
//
// The order is part of the contract. The drawdown kill-switch runs first so a
// blown-up agent gets one consistent reason rather than whichever limit it
// happened to breach next.
func Check(l Limits, s State, o Order) Verdict {
	if s.Halted {
		return reject("halted", "agent is halted for this session")
	}

	if v, halted := CheckDrawdown(l, s); halted {
		return v
	}

	if len(l.AllowedSymbols) > 0 && !contains(l.AllowedSymbols, o.Symbol) {
		return reject("symbol_not_allowed", "%s is not in this agent's universe", o.Symbol)
	}

	if !o.MarketOpen {
		return reject("market_closed", "%s is closed right now", o.Symbol)
	}

	if !(o.Qty > 0) || isNotFinite(o.Qty) {
		return reject("invalid_qty", "quantity %v is not tradable", o.Qty)
	}
	if !(o.ReferencePrice > 0) || isNotFinite(o.ReferencePrice) {
		return reject("no_price", "no usable price for %s", o.Symbol)
	}

	isBuy := equalFold(o.Side, "buy")
	signedQty := o.Qty
	if !isBuy {
		signedQty = -o.Qty
	}

	// Fat-finger collar. An LLM that emits a price with a misplaced decimal
	// point should not be able to post it.
	if o.LimitPrice != nil {
		limit := *o.LimitPrice
		if !(limit > 0) || isNotFinite(limit) {
			return reject("invalid_limit", "limit price %v is not usable", limit)
		}
		if l.PriceCollarFrac > 0 && o.MidPrice > 0 {
			away := abs(limit-o.MidPrice) / o.MidPrice
			if away > l.PriceCollarFrac {
				return reject("price_collar",
					"limit %.4f is %.1f%% from mid %.4f, outside the %.1f%% collar",
					limit, away*100, o.MidPrice, l.PriceCollarFrac*100)
			}
		}
	}

	if s.OrdersThisTick >= l.MaxOrdersPerTick {
		return reject("order_rate",
			"already placed %d orders this tick (limit %d)",
			s.OrdersThisTick, l.MaxOrdersPerTick)
	}

	orderNotional := o.Qty * o.ReferencePrice
	if l.MaxOrderNotional > 0 && orderNotional > l.MaxOrderNotional {
		return reject("order_notional",
			"order of $%.2f exceeds the $%.2f per-order limit",
			orderNotional, l.MaxOrderNotional)
	}

	newPosition := s.PositionQty + signedQty

	if !l.AllowShort && newPosition < 0 {
		return reject("short_not_allowed",
			"this would leave a short position of %.4f", newPosition)
	}

	newPositionNotional := abs(newPosition) * o.ReferencePrice
	if l.MaxPositionNotional > 0 && newPositionNotional > l.MaxPositionNotional {
		return reject("position_notional",
			"resulting position of $%.2f exceeds the $%.2f cap",
			newPositionNotional, l.MaxPositionNotional)
	}

	// Gross exposure is checked on the change this order makes to *this*
	// instrument's leg, so an order that reduces a position is never blocked by
	// an exposure limit it is helping to satisfy.
	oldLeg := abs(s.PositionQty) * o.ReferencePrice
	newGross := s.GrossExposure - oldLeg + newPositionNotional
	if l.MaxGrossExposure > 0 && newGross > l.MaxGrossExposure {
		return reject("gross_exposure",
			"gross exposure would reach $%.2f, over the $%.2f cap",
			newGross, l.MaxGrossExposure)
	}

	return allow
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// isNotFinite reports NaN and infinities without importing math, so the rule
// set reads the same as the Rust version line for line.
func isNotFinite(v float64) bool {
	return v != v || v > 1e308 || v < -1e308
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
