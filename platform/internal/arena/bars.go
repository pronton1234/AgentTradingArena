package arena

import (
	"sync"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// barBuilder aggregates ticks into OHLCV bars over the arena's tick interval.
//
// Deliberately trivial: this is bookkeeping, not analysis. Every indicator is
// computed inside the engine from the bars this produces, so there is exactly
// one implementation of the interesting math and it is shared with the backtest.
type barBuilder struct {
	mu   sync.Mutex
	bars map[string]*partialBar
}

type partialBar struct {
	open, high, low, close float64
	volume                 float64
	lastVolume             float64
	ts                     int64
	ticks                  int
}

func newBarBuilder() *barBuilder {
	return &barBuilder{bars: map[string]*partialBar{}}
}

func (b *barBuilder) add(t model.Tick) {
	price := t.Last
	if price <= 0 {
		price = t.Mid()
	}
	if price <= 0 {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	cur, ok := b.bars[t.Symbol]
	if !ok {
		b.bars[t.Symbol] = &partialBar{
			open: price, high: price, low: price, close: price,
			volume: 0, lastVolume: t.Volume, ts: t.TsNano, ticks: 1,
		}
		return
	}
	if price > cur.high {
		cur.high = price
	}
	if price < cur.low {
		cur.low = price
	}
	cur.close = price
	cur.ts = t.TsNano
	cur.ticks++

	// Feeds report volume differently: some accumulate within an interval,
	// others send a running total. Take the increase when it rises and the raw
	// figure when it resets, so neither shape produces a negative bar.
	if t.Volume >= cur.lastVolume {
		cur.volume += t.Volume - cur.lastVolume
	} else {
		cur.volume += t.Volume
	}
	cur.lastVolume = t.Volume
}

// Bar is a completed interval.
type Bar struct {
	Symbol                 string
	Ts                     int64
	Open, High, Low, Close float64
	Volume                 float64
	Ticks                  int
}

// harvest returns the bars formed since the last call and starts new ones.
//
// The new bar opens at the previous close rather than at zero, so a symbol that
// prints no ticks in an interval still produces a continuous series instead of
// a gap the indicators would read as a crash.
func (b *barBuilder) harvest() []Bar {
	b.mu.Lock()
	defer b.mu.Unlock()

	out := make([]Bar, 0, len(b.bars))
	for symbol, cur := range b.bars {
		if cur.ticks == 0 && cur.close <= 0 {
			continue
		}
		out = append(out, Bar{
			Symbol: symbol, Ts: cur.ts,
			Open: cur.open, High: cur.high, Low: cur.low, Close: cur.close,
			Volume: cur.volume, Ticks: cur.ticks,
		})
		b.bars[symbol] = &partialBar{
			open: cur.close, high: cur.close, low: cur.close, close: cur.close,
			lastVolume: cur.lastVolume, ts: cur.ts, ticks: 0,
		}
	}
	return out
}
