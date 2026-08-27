package marketdata

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// decode is how a real response reaches bar(), so the tests go through the
// same JSON the venue actually sends rather than hand-built structs.
func decode(t *testing.T, raw string) kalshiCandle {
	t.Helper()
	var k kalshiCandle
	if err := json.Unmarshal([]byte(raw), &k); err != nil {
		t.Fatal(err)
	}
	return k
}

// A period that traded carries real OHLC, and it must be used as-is.
func TestATradedPeriodUsesItsTradePrices(t *testing.T) {
	k := decode(t, `{
      "end_period_ts": 1787252400,
      "price": {"open_dollars":"0.17","high_dollars":"0.22","low_dollars":"0.16",
                "close_dollars":"0.19","previous_dollars":"0.15"},
      "yes_bid": {"close_dollars":"0.18"},
      "yes_ask": {"close_dollars":"0.20"},
      "volume_fp": "55.00"}`)

	bar, ok := k.bar()
	if !ok {
		t.Fatal("a traded period produced no bar")
	}
	if bar.O != 0.17 || bar.H != 0.22 || bar.L != 0.16 || bar.C != 0.19 {
		t.Fatalf("OHLC = %.2f/%.2f/%.2f/%.2f, want 0.17/0.22/0.16/0.19", bar.O, bar.H, bar.L, bar.C)
	}
	if bar.V != 55 {
		t.Errorf("volume = %v, want 55", bar.V)
	}
	if bar.Ts != 1787252400*int64(time.Second) {
		t.Errorf("Ts = %d, not nanoseconds", bar.Ts)
	}
	// The book must not leak into a period that has its own trades.
	if bar.C == 0.19 && bar.H == 0.20 {
		t.Error("the ask bled into the high")
	}
}

// A quiet period has no trade price at all — only a book. Drawing the previous
// trade as if it were this period's would claim a trade happened that did not.
func TestAQuietPeriodIsFlatAtTheMidpoint(t *testing.T) {
	k := decode(t, `{
      "end_period_ts": 1787803200,
      "price": {"previous_dollars":"0.18"},
      "yes_bid": {"close_dollars":"0.14"},
      "yes_ask": {"close_dollars":"0.20"},
      "volume_fp": "0.00"}`)

	bar, ok := k.bar()
	if !ok {
		t.Fatal("a quiet period produced no bar")
	}
	const mid = 0.17
	if bar.O != mid || bar.H != mid || bar.L != mid || bar.C != mid {
		t.Fatalf("OHLC = %.3f/%.3f/%.3f/%.3f, want a flat bar at %.2f", bar.O, bar.H, bar.L, bar.C, mid)
	}
	// Volume is what distinguishes the two cases on the chart; inventing any
	// here would erase the distinction.
	if bar.V != 0 {
		t.Errorf("volume = %v, want 0", bar.V)
	}
}

// With no book either, the last trade is the only honest answer left.
func TestWithNoBookTheLastTradeCarries(t *testing.T) {
	k := decode(t, `{"end_period_ts": 1787803200,
      "price": {"previous_dollars":"0.42"}, "volume_fp": "0.00"}`)

	bar, ok := k.bar()
	if !ok {
		t.Fatal("no bar produced")
	}
	if bar.C != 0.42 || bar.O != 0.42 {
		t.Fatalf("OHLC did not carry the previous trade: %+v", bar)
	}
}

// A period with nothing in it is not a bar at zero. A zero on a probability
// chart reads as "this will not happen", which is a very different claim from
// "we do not know".
func TestAnEmptyPeriodIsDropped(t *testing.T) {
	for name, raw := range map[string]string{
		"nothing at all": `{"end_period_ts": 1787803200, "volume_fp":"0.00"}`,
		"no timestamp":   `{"price":{"previous_dollars":"0.42"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if bar, ok := decode(t, raw).bar(); ok {
				t.Fatalf("produced a bar from nothing: %+v", bar)
			}
		})
	}
}

func TestPartialTradePricesFallBackRatherThanDrawZeros(t *testing.T) {
	// close without open is not a candle; taking it would draw a bar from 0.
	k := decode(t, `{"end_period_ts": 1787803200,
      "price": {"close_dollars":"0.19","previous_dollars":"0.18"},
      "yes_bid": {"close_dollars":"0.14"}, "yes_ask": {"close_dollars":"0.20"},
      "volume_fp": "3.00"}`)

	bar, ok := k.bar()
	if !ok {
		t.Fatal("no bar produced")
	}
	if bar.O == 0 || bar.L == 0 {
		t.Fatalf("a partial price object drew a bar from zero: %+v", bar)
	}
	if bar.O != 0.17 {
		t.Errorf("expected the midpoint fallback, got %+v", bar)
	}
}

func TestEventReachIsOfferedForEventMarkets(t *testing.T) {
	reach := ReachFor(model.ClassEvent)
	got := map[Interval]int{}
	for _, r := range reach {
		got[r.Interval] = r.MaxDays
	}
	// Kalshi has three period widths and no others.
	if len(reach) != 3 {
		t.Fatalf("offered %d resolutions: %+v", len(reach), reach)
	}
	for _, i := range []Interval{OneMinute, OneHour, OneDay} {
		if _, ok := got[i]; !ok {
			t.Errorf("%s is not offered for event markets", i)
		}
	}
	// Offering 5m or 15m would promise a bar nothing can serve.
	for _, i := range []Interval{FiveMinutes, FifteenMinute, SixHours} {
		if _, ok := got[i]; ok {
			t.Errorf("%s is offered but kalshi does not serve it", i)
		}
	}
	if got[OneDay] != 0 {
		t.Errorf("daily reach = %d days; it is bounded by the contract, not a retention window", got[OneDay])
	}
}

func TestEventChartsSayWhenKalshiIsNotConfigured(t *testing.T) {
	c := NewCandles(NewCatalog())
	// No Kalshi client: the deployment has no credentials.
	_, err := c.GetWithClass(t.Context(), "KXANY-26-X", model.ClassEvent,
		OneDay, time.Now().AddDate(0, 0, -30), time.Now())
	if err == nil {
		t.Fatal("charted an event market with no credentials configured")
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Errorf("error does not say what is wrong: %v", err)
	}
}

// A named range means "the last month of this market", not "the last month of
// the calendar". A contract that settled in July has no history in the calendar
// month ending today, and coming back empty is the wrong answer — the window
// slides back to end at settlement.
func TestASettledContractShowsItsOwnLastMonth(t *testing.T) {
	opened := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	closed := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 8, 27, 0, 0, 0, 0, time.UTC)

	from, to, ok := clampToLife(now.AddDate(0, 0, -30), now, opened, closed)
	if !ok {
		t.Fatal("a settled contract produced no window at all")
	}
	if !to.Equal(closed) {
		t.Errorf("window ends %v, want settlement at %v", to, closed)
	}
	if !from.Equal(closed.AddDate(0, 0, -30)) {
		t.Errorf("window starts %v, want 30 days before settlement", from)
	}
	if !from.Before(to) {
		t.Fatal("the window is inverted")
	}
}

func TestARangeLongerThanTheContractIsClampedToItsBirthday(t *testing.T) {
	opened := time.Date(2025, 5, 10, 0, 0, 0, 0, time.UTC)
	closed := time.Date(2029, 11, 7, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 8, 27, 0, 0, 0, 0, time.UTC)

	from, to, ok := clampToLife(now.AddDate(-5, 0, 0), now, opened, closed)
	if !ok {
		t.Fatal("no window")
	}
	if !from.Equal(opened) {
		t.Errorf("window starts %v, want the day it listed %v", from, opened)
	}
	if !to.Equal(now) {
		t.Errorf("window ends %v, want now for a live contract", to)
	}
}

func TestAWindowThatCannotOverlapIsRefusedClearly(t *testing.T) {
	opened := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	// Settles before it opens: nonsense data, and the answer is no window.
	if _, _, ok := clampToLife(
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
		opened, time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)); ok {
		t.Fatal("produced a window from an impossible lifetime")
	}
}

// Somebody who picks "all" cares about the range, not the bar width they
// happened to be on. A minute bar cannot span sixteen months, and quietly
// showing three days under a button labelled ALL is the wrong answer.
func TestAWideRangeWidensTheBarRatherThanShrinkingTheRange(t *testing.T) {
	got, changed := intervalCovering(model.ClassEvent, OneMinute, 16*30*24*time.Hour)
	if !changed {
		t.Fatal("a minute bar was left to cover sixteen months")
	}
	if got != OneDay {
		t.Fatalf("widened to %s, want 1d", got)
	}
}

func TestABarThatAlreadyFitsIsLeftAlone(t *testing.T) {
	if _, changed := intervalCovering(model.ClassEvent, OneMinute, 2*24*time.Hour); changed {
		t.Error("widened a bar that already covered the window")
	}
	if _, changed := intervalCovering(model.ClassEvent, OneHour, 30*24*time.Hour); changed {
		t.Error("widened an hourly bar over a month, which it covers")
	}
}

func TestWideningPicksTheFinestBarThatFits(t *testing.T) {
	// 100 days: too wide for 1m (3), fits 1h (200). It must not jump to 1d.
	got, changed := intervalCovering(model.ClassEvent, OneMinute, 100*24*time.Hour)
	if !changed || got != OneHour {
		t.Fatalf("widened to %s, want the finest that fits (1h)", got)
	}
}
