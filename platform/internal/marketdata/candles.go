// Candles: OHLCV bars for the chart.
//
// Separate from history.go, which writes CSV files for the Rust engine to
// replay. This serves JSON to a browser at whatever granularity it asks for,
// and the two have genuinely different jobs: the engine wants one long series
// on disk, the chart wants a window at a resolution that changes as somebody
// scrolls.
//
// The awkward part is that free data has real limits, and they differ per
// market. Yahoo will not give a minute bar older than a week; Coinbase will
// give one from three years ago. Rather than pretend otherwise, every response
// says what resolutions exist for that symbol, so the UI can offer the ones
// that work instead of failing on the ones that do not.

package marketdata

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Interval is a bar width.
type Interval string

const (
	OneMinute     Interval = "1m"
	FiveMinutes   Interval = "5m"
	FifteenMinute Interval = "15m"
	OneHour       Interval = "1h"
	SixHours      Interval = "6h"
	OneDay        Interval = "1d"
)

// Duration is how much time one bar covers.
func (i Interval) Duration() time.Duration {
	switch i {
	case OneMinute:
		return time.Minute
	case FiveMinutes:
		return 5 * time.Minute
	case FifteenMinute:
		return 15 * time.Minute
	case OneHour:
		return time.Hour
	case SixHours:
		return 6 * time.Hour
	case OneDay:
		return 24 * time.Hour
	}
	return 0
}

func (i Interval) valid() bool { return i.Duration() > 0 }

// Candle is one bar. Short field names because a five-thousand-bar response
// with `open`/`high`/`low`/`close` spelled out is nearly half again as large,
// and this is the one endpoint that ships a lot of numbers.
type Candle struct {
	// Nanoseconds, as everywhere else in this system.
	Ts int64   `json:"ts"`
	O  float64 `json:"o"`
	H  float64 `json:"h"`
	L  float64 `json:"l"`
	C  float64 `json:"c"`
	V  float64 `json:"v"`
}

// Reach is how far back one interval goes for one market.
//
// These are the providers' real limits, measured rather than assumed. The UI
// reads them to decide which timeframe buttons to offer, so a button that
// cannot work is never shown.
type Reach struct {
	Interval Interval `json:"interval"`
	// How far back this interval is available, in days. Zero means unlimited
	// as far as we are concerned.
	MaxDays int `json:"max_days"`
}

// CandleSet is one response.
type CandleSet struct {
	Symbol   string   `json:"symbol"`
	Class    string   `json:"class"`
	Interval Interval `json:"interval"`
	Bars     []Candle `json:"bars"`
	// What else this symbol can be asked for, so the UI offers only what works.
	Available []Reach `json:"available"`
	// Set when the request asked for more history than the provider has at
	// this resolution, and it was served at the deepest available start.
	Truncated bool `json:"truncated,omitempty"`
	// Where the numbers came from, because a chart nobody can attribute is a
	// chart nobody should trust.
	Source string `json:"source"`
}

// MaxBars caps one response.
//
// Five thousand bars is more than a screen can distinguish and about 250KB on
// the wire. Beyond it the answer is a coarser interval, not more points.
const MaxBars = 5000

// --- reach per market ------------------------------------------------------

// Measured against the live providers, not taken from documentation. Yahoo
// refuses a 1m request past seven days outright; Coinbase served a 1m bar from
// 2022 without complaint.
var cryptoReach = []Reach{
	{OneMinute, 0}, {FiveMinutes, 0}, {FifteenMinute, 0},
	{OneHour, 0}, {SixHours, 0}, {OneDay, 0},
}

var equityReach = []Reach{
	{OneMinute, 7}, {FiveMinutes, 60}, {OneHour, 730}, {OneDay, 0},
}

// ReachFor reports what resolutions a symbol supports.
func ReachFor(class model.AssetClass) []Reach {
	if class == model.ClassEquity {
		return equityReach
	}
	return cryptoReach
}

// Supported reports whether an interval can serve a window that far back.
func Supported(class model.AssetClass, interval Interval, from time.Time) (bool, int) {
	days := int(time.Since(from).Hours()/24) + 1
	for _, r := range ReachFor(class) {
		if r.Interval != interval {
			continue
		}
		if r.MaxDays == 0 || days <= r.MaxDays {
			return true, r.MaxDays
		}
		return false, r.MaxDays
	}
	return false, 0
}

// --- the service -----------------------------------------------------------

type Candles struct {
	Client  *http.Client
	Catalog *Catalog

	// Where each provider lives, overridable so tests need no network.
	CoinbaseBaseURL string
	YahooBaseURL    string

	mu    sync.Mutex
	cache map[string]cachedCandles
}

type cachedCandles struct {
	set     CandleSet
	fetched time.Time
}

func NewCandles(catalog *Catalog) *Candles {
	return &Candles{
		Client:          &http.Client{Timeout: 30 * time.Second},
		Catalog:         catalog,
		CoinbaseBaseURL: "https://api.exchange.coinbase.com",
		YahooBaseURL:    "https://query1.finance.yahoo.com",
		cache:           map[string]cachedCandles{},
	}
}

// cacheFor is how long a fetched window stays fresh.
//
// Tied to the bar width: a daily chart does not change meaningfully within a
// minute, and a one-minute chart does. The last bar is always forming, so the
// UI overlays the live price on top of it regardless.
func cacheFor(interval Interval) time.Duration {
	switch interval {
	case OneMinute, FiveMinutes:
		return 30 * time.Second
	case FifteenMinute, OneHour:
		return 2 * time.Minute
	default:
		return 15 * time.Minute
	}
}

// Get returns bars for a symbol between two times.
func (c *Candles) Get(ctx context.Context, symbol string, interval Interval, from, to time.Time) (CandleSet, error) {
	return c.GetWithClass(ctx, symbol, "", interval, from, to)
}

// GetWithClass is Get with a hint about what kind of instrument this is, for
// symbols the catalog has never seen.
func (c *Candles) GetWithClass(ctx context.Context, symbol string, hint model.AssetClass, interval Interval, from, to time.Time) (CandleSet, error) {
	if !interval.valid() {
		return CandleSet{}, fmt.Errorf("%q is not an interval this serves", interval)
	}
	if to.IsZero() {
		to = time.Now()
	}
	if !from.Before(to) {
		return CandleSet{}, fmt.Errorf("the window starts after it ends")
	}

	// The catalog knows the instruments the arena is running. Search can find
	// five hundred more, and a chart that only worked for the four the arena
	// happened to pick would make the search pointless — so an unknown symbol
	// is classified from the caller's hint or from its shape.
	inst, known := c.Catalog.Get(symbol)
	if !known {
		inst = model.Instrument{Symbol: symbol, Class: classOf(symbol, hint)}
	}

	// Clamp the request to what the provider will actually serve, and say so,
	// rather than returning an error the UI has to translate.
	truncated := false
	if ok, maxDays := Supported(inst.Class, interval, from); !ok && maxDays > 0 {
		from = time.Now().AddDate(0, 0, -maxDays)
		truncated = true
	}

	// Refuse a request that would be more bars than anyone can read. The answer
	// to "five years of minutes" is a coarser interval, not a bigger download.
	if span := to.Sub(from); interval.Duration() > 0 && span/interval.Duration() > MaxBars*3 {
		return CandleSet{}, fmt.Errorf(
			"that window is too long for %s bars; ask for a wider interval", interval)
	}

	key := fmt.Sprintf("%s|%s|%d|%d", symbol, interval, from.Unix()/60, to.Unix()/60)
	c.mu.Lock()
	if hit, ok := c.cache[key]; ok && time.Since(hit.fetched) < cacheFor(interval) {
		c.mu.Unlock()
		return hit.set, nil
	}
	c.mu.Unlock()

	var bars []Candle
	var source string
	var err error

	switch inst.Class {
	case model.ClassEquity:
		bars, source, err = c.yahoo(ctx, symbol, interval, from, to)
	case model.ClassCrypto:
		bars, source, err = c.coinbase(ctx, symbol, interval, from, to)
	default:
		// Kalshi contracts have no candle history worth drawing: they are
		// thinly traded, short-lived, and quoted in probability rather than
		// price. Saying so beats inventing a series.
		return CandleSet{}, fmt.Errorf("%s markets have no bar history here", inst.Class)
	}
	if err != nil {
		return CandleSet{}, err
	}

	set := CandleSet{
		Symbol:    symbol,
		Class:     string(inst.Class),
		Interval:  interval,
		Bars:      trim(bars, from, to),
		Available: ReachFor(inst.Class),
		Truncated: truncated,
		Source:    source,
	}

	c.mu.Lock()
	c.cache[key] = cachedCandles{set: set, fetched: time.Now()}
	// The cache is a window cache, not a store; a long session scrolling
	// around should not grow it without bound.
	if len(c.cache) > 256 {
		for k := range c.cache {
			delete(c.cache, k)
			if len(c.cache) <= 128 {
				break
			}
		}
	}
	c.mu.Unlock()
	return set, nil
}

// classOf works out what kind of instrument a symbol is.
//
// The hint wins when the caller has one — it came from a search result, which
// knew. Otherwise: a Coinbase pair is BASE-QUOTE against a known fiat or
// stablecoin, a Kalshi ticker starts with KX, and anything else is treated as
// a stock, which is the case where being wrong is cheapest (the provider
// simply reports no such symbol).
func classOf(symbol string, hint model.AssetClass) model.AssetClass {
	if hint != "" {
		return hint
	}
	upper := strings.ToUpper(symbol)
	if strings.HasPrefix(upper, "KX") {
		return model.ClassEvent
	}
	if i := strings.LastIndex(upper, "-"); i > 0 {
		switch upper[i+1:] {
		case "USD", "USDC", "USDT", "EUR", "GBP", "BTC", "ETH", "DAI":
			return model.ClassCrypto
		}
	}
	return model.ClassEquity
}

// trim drops anything outside the window and sorts oldest first.
//
// Providers disagree about order — Coinbase returns newest first — and a chart
// drawn from unsorted bars is a scribble.
func trim(bars []Candle, from, to time.Time) []Candle {
	lo, hi := from.UnixNano(), to.UnixNano()
	out := make([]Candle, 0, len(bars))
	for _, b := range bars {
		if b.Ts >= lo && b.Ts <= hi {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ts < out[j].Ts })
	if len(out) > MaxBars {
		out = out[len(out)-MaxBars:]
	}
	return out
}
