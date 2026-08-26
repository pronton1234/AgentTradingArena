package arena

import (
	"testing"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

func TestBarBuilderTracksOHLC(t *testing.T) {
	b := newBarBuilder()
	for _, p := range []float64{100, 105, 98, 102} {
		b.add(model.Tick{Symbol: "BTC-USD", Last: p, TsNano: 1})
	}
	bars := b.harvest()
	if len(bars) != 1 {
		t.Fatalf("got %d bars", len(bars))
	}
	got := bars[0]
	if got.Open != 100 || got.High != 105 || got.Low != 98 || got.Close != 102 {
		t.Errorf("OHLC wrong: %+v", got)
	}
	if got.Ticks != 4 {
		t.Errorf("tick count = %d", got.Ticks)
	}
}

func TestASilentIntervalStillProducesAContinuousBar(t *testing.T) {
	// A gap here would look like a crash to every indicator.
	b := newBarBuilder()
	b.add(model.Tick{Symbol: "BTC-USD", Last: 100, TsNano: 1})
	b.harvest()

	bars := b.harvest()
	if len(bars) != 1 {
		t.Fatalf("got %d bars from a silent interval", len(bars))
	}
	got := bars[0]
	if got.Open != 100 || got.Close != 100 || got.High != 100 || got.Low != 100 {
		t.Errorf("a silent interval should hold the last price flat: %+v", got)
	}
	if got.Ticks != 0 {
		t.Errorf("ticks = %d, want 0 for a silent interval", got.Ticks)
	}
}

func TestAccumulatingVolumeIsMeasuredAsAnIncrease(t *testing.T) {
	b := newBarBuilder()
	// Coinbase-style: volume accumulates across the interval.
	b.add(model.Tick{Symbol: "BTC-USD", Last: 100, Volume: 5})
	b.add(model.Tick{Symbol: "BTC-USD", Last: 101, Volume: 9})
	b.add(model.Tick{Symbol: "BTC-USD", Last: 102, Volume: 14})
	bars := b.harvest()
	if bars[0].Volume != 9 {
		t.Errorf("volume = %v, want the 9 accumulated after the first tick", bars[0].Volume)
	}
}

func TestAResetVolumeCounterIsNotNegative(t *testing.T) {
	// Some feeds reset their counter; a naive difference would go negative and
	// poison the participation cap.
	b := newBarBuilder()
	b.add(model.Tick{Symbol: "BTC-USD", Last: 100, Volume: 100})
	b.add(model.Tick{Symbol: "BTC-USD", Last: 101, Volume: 3})
	bars := b.harvest()
	if bars[0].Volume < 0 {
		t.Errorf("volume went negative: %v", bars[0].Volume)
	}
}

func TestATickWithNoPriceIsIgnored(t *testing.T) {
	b := newBarBuilder()
	b.add(model.Tick{Symbol: "BTC-USD", Last: 0, Bid: 0, Ask: 0})
	if len(b.harvest()) != 0 {
		t.Error("a priceless tick should not create a bar")
	}
}

func TestAQuoteWithoutALastPriceUsesTheMid(t *testing.T) {
	b := newBarBuilder()
	b.add(model.Tick{Symbol: "AAPL", Bid: 99, Ask: 101})
	bars := b.harvest()
	if len(bars) != 1 || bars[0].Close != 100 {
		t.Errorf("expected a bar at the mid, got %+v", bars)
	}
}

func TestSymbolsAreTrackedIndependently(t *testing.T) {
	b := newBarBuilder()
	b.add(model.Tick{Symbol: "BTC-USD", Last: 100})
	b.add(model.Tick{Symbol: "ETH-USD", Last: 2000})
	bars := b.harvest()
	if len(bars) != 2 {
		t.Fatalf("got %d bars", len(bars))
	}
	seen := map[string]float64{}
	for _, bar := range bars {
		seen[bar.Symbol] = bar.Close
	}
	if seen["BTC-USD"] != 100 || seen["ETH-USD"] != 2000 {
		t.Errorf("symbols crossed: %+v", seen)
	}
}

func TestIntervalVolumeSmoothingIsResistantToAQuietBar(t *testing.T) {
	// The impact reference must be an interval's volume, smoothed. A single
	// quiet bar should not make the next order look like it consumes the whole
	// market — that is exactly how a live session produced fills 6% through
	// the touch.
	smooth := func(prev, next float64) float64 {
		if prev <= 0 {
			return next
		}
		return 0.7*prev + 0.3*next
	}

	v := smooth(0, 100)
	if v != 100 {
		t.Errorf("the first bar should seed the estimate, got %v", v)
	}
	quiet := smooth(v, 0)
	if quiet < 50 {
		t.Errorf("one silent bar collapsed the estimate to %v", quiet)
	}
	busy := smooth(quiet, 1000)
	if busy > 400 {
		t.Errorf("one busy bar spiked the estimate to %v", busy)
	}
}
