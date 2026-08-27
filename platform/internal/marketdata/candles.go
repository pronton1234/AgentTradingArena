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
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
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

	// For an event contract: when it opened and when it settles, in
	// nanoseconds. Zero for markets that have always existed and always will.
	// The UI uses these to offer ranges the contract actually spans.
	OpenedAt int64 `json:"opened_at,omitempty"`
	ClosesAt int64 `json:"closes_at,omitempty"`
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

// Kalshi serves three period widths and no others, and caps a request at 5,000
// candles — which is what bounds the minute and hour rows here rather than any
// retention policy. Daily is unbounded by the venue; what bounds it in practice
// is the contract, which did not exist before it opened.
var eventReach = []Reach{
	{OneMinute, 3}, {OneHour, 200}, {OneDay, 0},
}

// ReachFor reports what resolutions a symbol supports.
func ReachFor(class model.AssetClass) []Reach {
	switch class {
	case model.ClassEquity:
		return equityReach
	case model.ClassEvent:
		return eventReach
	}
	return cryptoReach
}

// Supported reports whether an interval can serve a window that far back.
//
// For an event contract the number is a cap on the span of one request rather
// than a retention horizon, so the caller compares it against the window it
// wants rather than against the distance from today. See GetWithClass.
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
	// Prediction markets need a signed client, so this is the feed's rather
	// than a base URL. Nil means the deployment has no Kalshi credentials, and
	// event charts say so instead of failing obscurely.
	Kalshi *Kalshi

	mu    sync.Mutex
	cache map[string]cachedCandles
	lives map[string]cachedLife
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
		cls := hint
		if cls == "" {
			cls = InferClass(symbol)
		}
		inst = model.Instrument{Symbol: symbol, Class: cls}
	}

	// A market the venue does not serve at this resolution gets the nearest one
	// it does, rather than an error. The chart carries its interval across a
	// market switch — 5m is fine for a stock and does not exist on Kalshi — and
	// refusing would leave somebody staring at an empty panel with no way to
	// discover which buttons work. The response says which interval was really
	// used, so the controls correct themselves.
	if !supportedInterval(inst.Class, interval) {
		interval = nearestInterval(inst.Class, interval)
	}

	// An event contract did not exist before it opened and stops moving once it
	// settles, so a request for five years of a week-old market is clamped to
	// the week rather than refused. This runs before the bar-count check below,
	// so a long range on a short-lived contract is an ordinary small answer
	// instead of "that window is too long".
	truncated := false
	if inst.Class == model.ClassEvent {
		if life, ok := c.eventLife(ctx, symbol); ok {
			// A named range like "1 month" means "the last month of this
			// market", not "the last month of the calendar". For a contract
			// that settled in July, the calendar month ending today contains
			// none of its life — so the window slides back to end at
			// settlement rather than coming back empty.
			clamped, end, ok := clampToLife(from, to, life.opened, life.closes)
			if !ok {
				return CandleSet{}, fmt.Errorf(
					"%s has no history in that window — it ran from %s to %s",
					symbol, life.opened.Format("2 Jan 2006"), life.closes.Format("2 Jan 2006"))
			}
			if !clamped.Equal(from) || !end.Equal(to) {
				truncated = true
			}
			from, to = clamped, end
		}
	}

	// Clamp the request to what the provider will actually serve, and say so,
	// rather than returning an error the UI has to translate.
	//
	// The two market kinds mean different things by their limits, and treating
	// them alike is how a settled contract ended up asking Kalshi for a window
	// that started after it finished. For equities the limit is retention —
	// Yahoo has no minute bar older than a week, full stop — so the window is
	// re-anchored to now. For prediction markets it is a cap on how much one
	// request may cover, and the data further back exists; there the *span* is
	// trimmed, ending wherever the caller was already looking.
	if inst.Class == model.ClassEvent {
		// Somebody who picks a range cares about the range. If the bar they
		// happen to have selected cannot cover it — a minute bar over sixteen
		// months — widen the bar rather than quietly shortening the window, so
		// "all" shows all of it. Only when no width covers the span is the
		// window trimmed.
		if wider, ok := intervalCovering(inst.Class, interval, to.Sub(from)); ok {
			interval = wider
		}
		if maxDays := maxSpanDays(inst.Class, interval); maxDays > 0 {
			if span := to.Sub(from); span > time.Duration(maxDays)*24*time.Hour {
				from = to.AddDate(0, 0, -maxDays)
				truncated = true
			}
		}
	} else if ok, maxDays := Supported(inst.Class, interval, from); !ok && maxDays > 0 {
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
	case model.ClassEvent:
		bars, source, err = c.kalshi(ctx, symbol, interval, from, to)
	default:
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

	// An event contract has a birthday and a deadline, and both are real
	// limits on what a chart can show: asking for five years of a contract
	// that opened last Tuesday is not a data problem to apologise for, it is
	// a question with a short answer. Sending them lets the UI offer the
	// ranges that exist instead of the ones that happen to be conventional.
	if inst.Class == model.ClassEvent {
		if life, ok := c.eventLife(ctx, symbol); ok {
			set.OpenedAt = life.opened.UnixNano()
			set.ClosesAt = life.closes.UnixNano()
		}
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

// --- how long a contract has existed ---------------------------------------

// eventLife is when a prediction market opened and when it settles.
type eventLife struct {
	opened time.Time
	closes time.Time
}

// eventLife looks up a contract's lifetime, cached.
//
// Cached hard because it barely changes — an open time is fixed once the market
// exists, and a close time moves rarely — while the chart asks for it on every
// pan and zoom. Without the cache, scrolling a chart would sign an RSA request
// per frame.
func (c *Candles) eventLife(ctx context.Context, symbol string) (eventLife, bool) {
	if c.Kalshi == nil {
		return eventLife{}, false
	}

	c.mu.Lock()
	if hit, ok := c.lives[symbol]; ok && time.Since(hit.fetched) < time.Hour {
		c.mu.Unlock()
		return hit.life, hit.known
	}
	c.mu.Unlock()

	life, known := c.fetchEventLife(ctx, symbol)

	c.mu.Lock()
	if c.lives == nil {
		c.lives = map[string]cachedLife{}
	}
	// Negative results are cached too, so a symbol Kalshi does not know does
	// not produce a signed request on every frame either.
	c.lives[symbol] = cachedLife{life: life, known: known, fetched: time.Now()}
	c.mu.Unlock()
	return life, known
}

func (c *Candles) fetchEventLife(ctx context.Context, symbol string) (eventLife, bool) {
	raw, err := c.Kalshi.Raw(ctx, "/markets/"+symbol, "")
	if err != nil {
		return eventLife{}, false
	}
	var resp struct {
		Market struct {
			OpenTime  string `json:"open_time"`
			CloseTime string `json:"close_time"`
		} `json:"market"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return eventLife{}, false
	}

	var life eventLife
	if t, err := time.Parse(time.RFC3339, resp.Market.OpenTime); err == nil {
		life.opened = t
	}
	if t, err := time.Parse(time.RFC3339, resp.Market.CloseTime); err == nil {
		life.closes = t
	}
	return life, !life.opened.IsZero()
}

type cachedLife struct {
	life    eventLife
	known   bool
	fetched time.Time
}

// supportedInterval reports whether a market class serves this bar width.
func supportedInterval(class model.AssetClass, interval Interval) bool {
	for _, r := range ReachFor(class) {
		if r.Interval == interval {
			return true
		}
	}
	return false
}

// nearestInterval picks the closest bar width a class actually serves.
//
// Closest by duration rather than by position in a list: asking for 5m on a
// venue that has 1m and 1h should give 1m, not whichever happens to be first.
// Ties go to the finer bar, which loses no information.
func nearestInterval(class model.AssetClass, want Interval) Interval {
	available := ReachFor(class)
	if len(available) == 0 {
		return want
	}
	target := want.Duration()
	best := available[0].Interval
	bestGap := time.Duration(1<<62 - 1)
	for _, r := range available {
		gap := r.Interval.Duration() - target
		if gap < 0 {
			gap = -gap
		}
		if gap < bestGap || (gap == bestGap && r.Interval.Duration() < best.Duration()) {
			best, bestGap = r.Interval, gap
		}
	}
	return best
}

// clampToLife fits a requested window inside a contract's lifetime.
//
// A named range like "1 month" means the last month *of this market*, not the
// last month of the calendar: a contract that settled in July has no history in
// the month ending today, and returning nothing is a worse answer than
// returning its final month. So the window slides back to end at settlement,
// keeping the span the caller asked for, and is then trimmed at the day the
// contract listed.
func clampToLife(from, to, opened, closes time.Time) (time.Time, time.Time, bool) {
	span := to.Sub(from)
	if !closes.IsZero() && to.After(closes) {
		to = closes
		from = to.Add(-span)
	}
	if !opened.IsZero() && from.Before(opened) {
		from = opened
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

// maxSpanDays is the widest window one request may cover at this resolution.
func maxSpanDays(class model.AssetClass, interval Interval) int {
	for _, r := range ReachFor(class) {
		if r.Interval == interval {
			return r.MaxDays
		}
	}
	return 0
}

// intervalCovering finds the finest bar width that can span this window.
//
// Reports false when the requested width already covers it, so a caller only
// widens when it has to. An unmetered width (MaxDays 0) covers anything.
func intervalCovering(class model.AssetClass, want Interval, span time.Duration) (Interval, bool) {
	fits := func(i Interval) bool {
		days := maxSpanDays(class, i)
		return days == 0 || span <= time.Duration(days)*24*time.Hour
	}
	if fits(want) {
		return want, false
	}

	best, found := want, false
	for _, r := range ReachFor(class) {
		if !fits(r.Interval) {
			continue
		}
		// The finest width that still covers the span keeps the most detail.
		if !found || r.Interval.Duration() < best.Duration() {
			best, found = r.Interval, true
		}
	}
	return best, found
}
