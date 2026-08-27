// Package billing decides what an account is allowed to do, and takes money
// for the difference.
//
// The tiers live here rather than in the API layer because two very different
// callers need the same answer: the handlers, before they start work, and the
// dashboard, before it draws a button. A rule written twice is a rule that will
// disagree with itself, and the version people see will be the wrong one.
package billing

import (
	"fmt"
	"time"
)

type Tier string

const (
	Free      Tier = "free"
	Pro       Tier = "pro"
	Unlimited Tier = "unlimited"
)

// Unmetered marks a limit that is not enforced.
//
// A sentinel rather than a nil pointer or a separate boolean: every comparison
// against it is an ordinary integer comparison, so there is no path where a
// forgotten nil check silently allows or denies something.
const Unmetered = -1

// Plan is everything one tier allows.
type Plan struct {
	Tier Tier   `json:"tier"`
	Name string `json:"name"`
	// Cents per month. Zero for free.
	PriceCents int `json:"price_cents"`
	// One line, for the pricing card.
	Pitch string `json:"pitch"`

	// BacktestsPerMonth caps runs in a calendar month. Unmetered for no cap.
	BacktestsPerMonth int `json:"backtests_per_month"`
	// BacktestsEver caps runs over the lifetime of the account, which is how
	// the free tier works: one look, not one look a month.
	BacktestsEver int `json:"backtests_ever"`
	// CanAuthor gates the agent builder and backtesting your own agents.
	CanAuthor bool `json:"can_author"`
	// Agents caps how many authored agents may exist at once.
	Agents int `json:"agents"`
	// CanDuel gates entering the rated ladder.
	CanDuel bool `json:"can_duel"`

	// What the pricing card lists. Written out rather than derived from the
	// numbers above: "100 backtests a month" and "unlimited backtests" are not
	// the same sentence, and generating either from an integer produces prose
	// nobody wants to read.
	Features []string `json:"features"`
}

// plans is the whole product, in one place.
//
// The free tier is deliberately a taste rather than a trial: one run, ever, of
// the agents we wrote, on whichever market you like. Enough to see that the
// numbers are real and that buy-and-hold is beating most strategies; not enough
// to do research for free.
var plans = map[Tier]Plan{
	Free: {
		Tier:              Free,
		Name:              "Free",
		PriceCents:        0,
		Pitch:             "See what the engine does, once.",
		BacktestsPerMonth: Unmetered,
		BacktestsEver:     1,
		CanAuthor:         false,
		Agents:            0,
		CanDuel:           false,
		Features: []string{
			"One backtest, ever, on any market",
			"The five built-in agents",
			"Watch the live arena and the ladder",
			"Full documentation and the decision contract",
		},
	},
	Pro: {
		Tier:              Pro,
		Name:              "Pro",
		PriceCents:        1200,
		Pitch:             "Build agents and test them properly.",
		BacktestsPerMonth: 100,
		BacktestsEver:     Unmetered,
		CanAuthor:         true,
		Agents:            10,
		CanDuel:           true,
		Features: []string{
			"Describe an agent and get real LangGraph code",
			"100 backtests a month, any market, up to five years",
			"Up to 10 agents at once",
			"Rated duels and a place on the ladder",
			"Bring your own model key",
		},
	},
	Unlimited: {
		Tier:              Unlimited,
		Name:              "Unlimited",
		PriceCents:        4000,
		Pitch:             "Stop counting runs.",
		BacktestsPerMonth: Unmetered,
		BacktestsEver:     Unmetered,
		CanAuthor:         true,
		Agents:            Unmetered,
		CanDuel:           true,
		Features: []string{
			"Everything in Pro",
			"Unlimited backtests",
			"Unlimited agents",
			"Priority in the sandbox queue",
			"Eligible for promotion into the live arena",
		},
	},
}

// Order is the order tiers are shown in, cheapest first.
var Order = []Tier{Free, Pro, Unlimited}

// PlanFor returns the plan for a tier, falling back to free.
//
// An unrecognised tier means the database holds something this build does not
// know about — a rolled-back deploy, most likely. Falling back to the least
// privileged plan is the only safe direction to be wrong in.
func PlanFor(t Tier) Plan {
	if p, ok := plans[t]; ok {
		return p
	}
	return plans[Free]
}

// Plans returns every plan, cheapest first.
func Plans() []Plan {
	out := make([]Plan, 0, len(Order))
	for _, t := range Order {
		out = append(out, plans[t])
	}
	return out
}

// Valid reports whether a tier is one this build knows.
func Valid(t Tier) bool {
	_, ok := plans[t]
	return ok
}

// Usage is what an account has actually done.
type Usage struct {
	BacktestsThisMonth int `json:"backtests_this_month"`
	BacktestsEver      int `json:"backtests_ever"`
	Agents             int `json:"agents"`
}

// Refusal explains why something is not allowed, in words meant for the person
// who tried it rather than for a log.
type Refusal struct {
	// Reason is shown to the person.
	Reason string
	// Upgrade is the cheapest tier that would allow it, empty if no tier would.
	Upgrade Tier
}

func (r *Refusal) Error() string { return r.Reason }

// AllowBacktest reports whether one more backtest is permitted.
//
// `custom` is whether the run includes an agent the person wrote, which is the
// line the free tier draws: the built-in agents are a demonstration, and a
// demonstration you can run against your own code is the product.
func AllowBacktest(t Tier, u Usage, custom bool) *Refusal {
	p := PlanFor(t)

	if custom && !p.CanAuthor {
		return &Refusal{
			Reason:  "Backtesting an agent you wrote is part of Pro.",
			Upgrade: Pro,
		}
	}
	if p.BacktestsEver != Unmetered && u.BacktestsEver >= p.BacktestsEver {
		return &Refusal{
			Reason: fmt.Sprintf(
				"The free plan includes %s. Pro adds 100 a month, on any market, with agents you write yourself.",
				plural(p.BacktestsEver, "backtest", "backtests")),
			Upgrade: Pro,
		}
	}
	if p.BacktestsPerMonth != Unmetered && u.BacktestsThisMonth >= p.BacktestsPerMonth {
		return &Refusal{
			Reason: fmt.Sprintf(
				"You have used all %d backtests this month. They reset on the 1st, or Unlimited removes the cap.",
				p.BacktestsPerMonth),
			Upgrade: Unlimited,
		}
	}
	return nil
}

// AllowAuthoring reports whether the agent builder is available.
func AllowAuthoring(t Tier, u Usage) *Refusal {
	p := PlanFor(t)
	if !p.CanAuthor {
		return &Refusal{
			Reason:  "Building an agent is part of Pro. The free plan runs the built-in agents only.",
			Upgrade: Pro,
		}
	}
	if p.Agents != Unmetered && u.Agents >= p.Agents {
		return &Refusal{
			Reason: fmt.Sprintf(
				"You have %s, which is the Pro limit. Delete one, or Unlimited removes the cap.",
				plural(u.Agents, "agent", "agents")),
			Upgrade: Unlimited,
		}
	}
	return nil
}

// AllowDuel reports whether the rated ladder is available.
func AllowDuel(t Tier) *Refusal {
	if !PlanFor(t).CanDuel {
		return &Refusal{
			Reason:  "Duels are rated, so they are part of Pro. Watching them is free.",
			Upgrade: Pro,
		}
	}
	return nil
}

// MonthStart is the boundary the monthly cap counts from.
//
// Calendar months rather than rolling 30 days: "resets on the 1st" is a
// sentence somebody can plan around, and a rolling window means the cap lifts
// at a different hour every day for reasons nobody can see.
func MonthStart(now time.Time) time.Time {
	y, m, _ := now.UTC().Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
