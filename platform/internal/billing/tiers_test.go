package billing

import (
	"strings"
	"testing"
	"time"
)

// The free plan is one look, ever — not one a month. That distinction is the
// whole shape of the product, so it gets a test of its own.
func TestFreeIsOneBacktestForever(t *testing.T) {
	if r := AllowBacktest(Free, Usage{}, false); r != nil {
		t.Fatalf("the first free backtest was refused: %v", r)
	}
	after := Usage{BacktestsEver: 1, BacktestsThisMonth: 1}
	if r := AllowBacktest(Free, after, false); r == nil {
		t.Fatal("a second free backtest was allowed")
	}

	// And a new month does not bring it back.
	nextMonth := Usage{BacktestsEver: 1, BacktestsThisMonth: 0}
	if r := AllowBacktest(Free, nextMonth, false); r == nil {
		t.Fatal("the free run came back the following month")
	}
}

func TestFreeCannotBacktestItsOwnAgents(t *testing.T) {
	// Even on the very first run, before any allowance is used.
	r := AllowBacktest(Free, Usage{}, true)
	if r == nil {
		t.Fatal("the free plan ran a custom agent")
	}
	if r.Upgrade != Pro {
		t.Errorf("pointed at %q, want pro", r.Upgrade)
	}
}

// Paying removes the counting entirely. Iterating on an agent is the point of
// the builder, and a loop that burns quota is a loop people stop running.
func TestPayingRemovesTheBacktestCap(t *testing.T) {
	heavy := Usage{BacktestsThisMonth: 5_000, BacktestsEver: 99_999}
	for _, tier := range []Tier{Pro, Unlimited} {
		if r := AllowBacktest(tier, heavy, true); r != nil {
			t.Errorf("%s was capped after heavy use: %v", tier, r)
		}
	}
}

// The monthly mechanism is still there for a plan that wants it, even though no
// current plan sets one. A limit that silently stopped working would be found
// the expensive way.
func TestTheMonthlyCapStillWorksWhereAPlanSetsOne(t *testing.T) {
	capped := Plan{BacktestsPerMonth: 10, BacktestsEver: Unmetered, CanAuthor: true}
	plans["test-capped"] = capped
	t.Cleanup(func() { delete(plans, "test-capped") })

	if r := AllowBacktest("test-capped", Usage{BacktestsThisMonth: 9}, true); r != nil {
		t.Fatalf("refused below the cap: %v", r)
	}
	if r := AllowBacktest("test-capped", Usage{BacktestsThisMonth: 10}, true); r == nil {
		t.Fatal("allowed a run past a cap the plan does set")
	}
}

func TestUnlimitedIsUnmetered(t *testing.T) {
	huge := Usage{BacktestsThisMonth: 1_000_000, BacktestsEver: 1_000_000, Agents: 1_000}
	if r := AllowBacktest(Unlimited, huge, true); r != nil {
		t.Fatalf("unlimited was capped: %v", r)
	}
	if r := AllowAuthoring(Unlimited, huge); r != nil {
		t.Fatalf("unlimited was capped on agents: %v", r)
	}
}

func TestAuthoringNeedsPro(t *testing.T) {
	if r := AllowAuthoring(Free, Usage{}); r == nil {
		t.Fatal("the free plan reached the agent builder")
	} else if r.Upgrade != Pro {
		t.Errorf("pointed at %q, want pro", r.Upgrade)
	}

	p := PlanFor(Pro)
	if r := AllowAuthoring(Pro, Usage{Agents: p.Agents - 1}); r != nil {
		t.Fatalf("refused below the agent limit: %v", r)
	}
	if r := AllowAuthoring(Pro, Usage{Agents: p.Agents}); r == nil {
		t.Fatal("allowed one agent past the Pro limit")
	}
}

func TestDuelsNeedPro(t *testing.T) {
	if AllowDuel(Free) == nil {
		t.Error("the free plan entered a rated duel")
	}
	if r := AllowDuel(Pro); r != nil {
		t.Errorf("pro was refused a duel: %v", r)
	}
	if r := AllowDuel(Unlimited); r != nil {
		t.Errorf("unlimited was refused a duel: %v", r)
	}
}

// An unknown tier is a rolled-back deploy, or a price added in the Stripe
// dashboard with no entry here. Free is the only safe direction to be wrong in.
func TestAnUnknownTierFallsBackToFree(t *testing.T) {
	if got := PlanFor("enterprise-platinum").Tier; got != Free {
		t.Fatalf("unknown tier resolved to %q", got)
	}
	if Valid("enterprise-platinum") {
		t.Error("an invented tier reported itself as valid")
	}
	if AllowAuthoring("enterprise-platinum", Usage{}) == nil {
		t.Error("an invented tier reached the agent builder")
	}
}

func TestRefusalsAreWrittenForPeople(t *testing.T) {
	for name, r := range map[string]*Refusal{
		"free, second run": AllowBacktest(Free, Usage{BacktestsEver: 1}, false),
		"free, own agent":  AllowBacktest(Free, Usage{}, true),
		"free, live":       AllowLive(Free, Usage{}),
		"pro, live":        AllowLive(Pro, Usage{}),
		"unlimited, live":  AllowLive(Unlimited, Usage{LiveAgents: 3}),
		"free, authoring":  AllowAuthoring(Free, Usage{}),
		"free, duel":       AllowDuel(Free),
	} {
		if r == nil {
			t.Fatalf("%s: expected a refusal", name)
		}
		if r.Reason == "" {
			t.Errorf("%s: refused with no reason", name)
		}
		if !Valid(r.Upgrade) {
			t.Errorf("%s: pointed at %q, which is not a plan", name, r.Upgrade)
		}
	}
}

func TestMonthStartIsTheFirstAtMidnightUTC(t *testing.T) {
	got := MonthStart(time.Date(2026, 3, 17, 23, 45, 0, 0, time.UTC))
	want := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("MonthStart = %v, want %v", got, want)
	}

	// And a local-time argument still lands on the UTC boundary, so the cap
	// does not reset at a different hour for people in different places.
	sydney, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skip("no tzdata")
	}
	got = MonthStart(time.Date(2026, 3, 1, 9, 0, 0, 0, sydney))
	if got.Month() != time.February {
		t.Fatalf("MonthStart in Sydney = %v; 9am on 1 March there is still February in UTC", got)
	}
}

func TestEveryPlanIsCoherent(t *testing.T) {
	for _, p := range Plans() {
		if p.Name == "" || p.Pitch == "" || len(p.Features) == 0 {
			t.Errorf("%s: has nothing to show on a pricing card", p.Tier)
		}
		if p.Tier != Free && p.PriceCents <= 0 {
			t.Errorf("%s: a paid plan costs nothing", p.Tier)
		}
		if p.Tier == Free && p.PriceCents != 0 {
			t.Errorf("free costs %d cents", p.PriceCents)
		}
		// Paying must not buy fewer backtests than not paying.
		if p.Tier != Free && p.BacktestsEver != Unmetered {
			t.Errorf("%s: a paid plan has a lifetime cap", p.Tier)
		}
	}
	if len(Plans()) != len(Order) {
		t.Error("a plan exists that is not in the display order")
	}
}

// Live is a concurrency limit, not a monthly one: the cost is a machine working
// continuously, not a job that finishes.
func TestLiveIsUnlimitedOnly(t *testing.T) {
	for _, tier := range []Tier{Free, Pro} {
		r := AllowLive(tier, Usage{})
		if r == nil {
			t.Errorf("%s reached the live arena", tier)
			continue
		}
		if r.Upgrade != Unlimited {
			t.Errorf("%s pointed at %q, want unlimited", tier, r.Upgrade)
		}
	}

	limit := PlanFor(Unlimited).LiveAgents
	if limit <= 0 {
		t.Fatalf("unlimited has %d live slots", limit)
	}
	if r := AllowLive(Unlimited, Usage{LiveAgents: limit - 1}); r != nil {
		t.Errorf("refused below the limit: %v", r)
	}
	if r := AllowLive(Unlimited, Usage{LiveAgents: limit}); r == nil {
		t.Error("allowed one live agent past the limit")
	}
}

// Running many at once must not be confused with having run many backtests.
func TestLiveAndBacktestAllowancesDoNotInterfere(t *testing.T) {
	busy := Usage{BacktestsThisMonth: 900, BacktestsEver: 900, LiveAgents: 0}
	if r := AllowLive(Unlimited, busy); r != nil {
		t.Errorf("backtest history blocked a live slot: %v", r)
	}
	if r := AllowBacktest(Unlimited, Usage{LiveAgents: 3}, true); r != nil {
		t.Errorf("live agents blocked a backtest: %v", r)
	}
}

func TestCapitalBounds(t *testing.T) {
	if got, err := CheckCapital(0); err != nil || got != DefaultCapital {
		t.Errorf("zero should mean the default: %v %v", got, err)
	}
	for _, ok := range []float64{MinCapital, 50_000, DefaultCapital, MaxCapital} {
		if got, err := CheckCapital(ok); err != nil || got != ok {
			t.Errorf("$%.0f was refused: %v", ok, err)
		}
	}
	// A silent clamp would let somebody read a $10M result as the answer to a
	// $100M question.
	for _, bad := range []float64{-1, 0.5, 999, MaxCapital + 1, 1e12} {
		if _, err := CheckCapital(bad); err == nil {
			t.Errorf("$%.0f was accepted", bad)
		}
	}
}

func TestCapitalRefusalSaysTheRange(t *testing.T) {
	_, err := CheckCapital(1e12)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"1,000", "10,000,000"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message does not name %s: %v", want, err)
		}
	}
}
