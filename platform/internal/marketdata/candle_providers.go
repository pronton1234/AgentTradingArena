package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// --- Coinbase --------------------------------------------------------------

// coinbaseGranularity maps an interval to the seconds Coinbase accepts. It
// takes a fixed set and rejects anything else, so 15m is served natively and
// 6h is not aggregated from something finer.
var coinbaseGranularity = map[Interval]int{
	OneMinute:     60,
	FiveMinutes:   300,
	FifteenMinute: 900,
	OneHour:       3600,
	SixHours:      21600,
	OneDay:        86400,
}

// coinbaseMaxBars is the most Coinbase returns per request.
//
// Undocumented in the response and enforced silently: ask for more and you get
// the most recent 300 with no indication that the rest was dropped. That is
// why this paginates rather than asking for a long window and hoping.
const coinbaseMaxBars = 300

func (c *Candles) coinbase(ctx context.Context, symbol string, interval Interval, from, to time.Time) ([]Candle, string, error) {
	granularity, ok := coinbaseGranularity[interval]
	if !ok {
		return nil, "", fmt.Errorf("coinbase does not serve %s bars", interval)
	}
	step := time.Duration(granularity) * time.Second

	var all []Candle
	// Walk backwards from the end: the most recent bars are the ones a chart
	// shows first, so a window that gets cut short is cut at the far end.
	windowEnd := to
	for len(all) < MaxBars {
		windowStart := windowEnd.Add(-step * coinbaseMaxBars)
		if windowStart.Before(from) {
			windowStart = from
		}

		batch, err := c.coinbaseBatch(ctx, symbol, granularity, windowStart, windowEnd)
		if err != nil {
			// A partial answer is far better than none: the chart draws what
			// it has rather than showing an error over a window that mostly
			// worked.
			if len(all) > 0 {
				break
			}
			return nil, "", err
		}
		if len(batch) == 0 {
			break
		}
		all = append(all, batch...)

		if !windowStart.After(from) {
			break
		}
		windowEnd = windowStart
	}
	return all, "coinbase", nil
}

func (c *Candles) coinbaseBatch(ctx context.Context, symbol string, granularity int, from, to time.Time) ([]Candle, error) {
	url := fmt.Sprintf("%s/products/%s/candles?granularity=%d&start=%s&end=%s",
		c.CoinbaseBaseURL, symbol, granularity,
		from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))

	raw, err := c.fetch(ctx, url, nil)
	if err != nil {
		return nil, err
	}

	// [[time, low, high, open, close, volume], ...] — an order that is easy to
	// get wrong, and wrong here means candles drawn upside down.
	var rows [][]float64
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("coinbase returned something unreadable: %w", err)
	}

	out := make([]Candle, 0, len(rows))
	for _, r := range rows {
		if len(r) < 6 {
			continue
		}
		out = append(out, Candle{
			Ts: int64(r[0]) * int64(time.Second),
			L:  r[1], H: r[2], O: r[3], C: r[4], V: r[5],
		})
	}
	return out, nil
}

// --- Yahoo -----------------------------------------------------------------

var yahooInterval = map[Interval]string{
	OneMinute:   "1m",
	FiveMinutes: "5m",
	OneHour:     "1h",
	OneDay:      "1d",
}

func (c *Candles) yahoo(ctx context.Context, symbol string, interval Interval, from, to time.Time) ([]Candle, string, error) {
	iv, ok := yahooInterval[interval]
	if !ok {
		return nil, "", fmt.Errorf("stock data is not available at %s here", interval)
	}

	url := fmt.Sprintf("%s/v8/finance/chart/%s?interval=%s&period1=%d&period2=%d",
		c.YahooBaseURL, symbol, iv, from.Unix(), to.Unix())

	raw, err := c.fetch(ctx, url, map[string]string{
		// Yahoo refuses a request with no browser-shaped user agent.
		"User-Agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)",
	})
	if err != nil {
		return nil, "", err
	}

	var parsed struct {
		Chart struct {
			Result []struct {
				Timestamp  []int64 `json:"timestamp"`
				Indicators struct {
					Quote []struct {
						Open   []*float64 `json:"open"`
						High   []*float64 `json:"high"`
						Low    []*float64 `json:"low"`
						Close  []*float64 `json:"close"`
						Volume []*float64 `json:"volume"`
					} `json:"quote"`
				} `json:"indicators"`
			} `json:"result"`
			Error *struct {
				Description string `json:"description"`
			} `json:"error"`
		} `json:"chart"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, "", fmt.Errorf("the stock data source returned something unreadable: %w", err)
	}
	if parsed.Chart.Error != nil {
		return nil, "", fmt.Errorf("stock data unavailable: %s", parsed.Chart.Error.Description)
	}
	if len(parsed.Chart.Result) == 0 || len(parsed.Chart.Result[0].Indicators.Quote) == 0 {
		return nil, "", fmt.Errorf("no bars came back for %s", symbol)
	}

	result := parsed.Chart.Result[0]
	q := result.Indicators.Quote[0]
	out := make([]Candle, 0, len(result.Timestamp))
	for i, ts := range result.Timestamp {
		if i >= len(q.Open) || i >= len(q.High) || i >= len(q.Low) ||
			i >= len(q.Close) || i >= len(q.Volume) {
			break
		}
		// A holiday, a halt, or a minute with no trade leaves nulls. Dropping
		// the bar is right: a gap in an equity chart is the truth, and filling
		// it invents a price nobody traded at.
		if q.Open[i] == nil || q.High[i] == nil || q.Low[i] == nil || q.Close[i] == nil {
			continue
		}
		volume := 0.0
		if q.Volume[i] != nil {
			volume = *q.Volume[i]
		}
		out = append(out, Candle{
			Ts: ts * int64(time.Second),
			O:  *q.Open[i], H: *q.High[i], L: *q.Low[i], C: *q.Close[i], V: volume,
		})
	}
	return out, "yahoo", nil
}

// --- shared ----------------------------------------------------------------

func (c *Candles) fetch(ctx context.Context, url string, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the market data source could not be reached: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the market data source returned HTTP %d", resp.StatusCode)
	}
	return raw, nil
}

// --- Kalshi ----------------------------------------------------------------

// kalshiPeriod maps an interval to the minutes Kalshi accepts.
//
// Only three exist. There is no 5m or 15m, and nothing aggregates them here:
// a 5-minute bar synthesised from 1-minute data would be indistinguishable in
// the response from one the venue served, and the two are not the same claim.
var kalshiPeriod = map[Interval]int{
	OneMinute: 1,
	OneHour:   60,
	OneDay:    1440,
}

// kalshiMaxCandles is the most Kalshi returns per request.
//
// Enforced loudly, unlike Coinbase: ask for more and the request is refused
// with a 400 naming the count, rather than silently truncated. That is the
// better behaviour, and it is why this pages.
const kalshiMaxCandles = 5000

func (c *Candles) kalshi(ctx context.Context, symbol string, interval Interval, from, to time.Time) ([]Candle, string, error) {
	if c.Kalshi == nil {
		return nil, "", fmt.Errorf("prediction markets are not configured on this deployment")
	}
	period, ok := kalshiPeriod[interval]
	if !ok {
		return nil, "", fmt.Errorf("kalshi serves 1m, 1h and 1d bars, not %s", interval)
	}
	step := time.Duration(period) * time.Minute

	// The series is the prefix before the first dash. Kalshi's market object
	// does not carry a series_ticker field, so there is nothing better to
	// derive it from — and the endpoint 400s clearly if this is ever wrong.
	series := symbol
	if i := strings.Index(symbol, "-"); i > 0 {
		series = symbol[:i]
	}

	var all []Candle
	windowEnd := to
	for len(all) < MaxBars {
		windowStart := windowEnd.Add(-step * kalshiMaxCandles)
		if windowStart.Before(from) {
			windowStart = from
		}

		batch, err := c.kalshiBatch(ctx, series, symbol, period, windowStart, windowEnd)
		if err != nil {
			if len(all) > 0 {
				break
			}
			return nil, "", err
		}
		if len(batch) == 0 {
			break
		}
		all = append(all, batch...)

		if !windowStart.After(from) {
			break
		}
		windowEnd = windowStart
	}
	return all, "kalshi", nil
}

// kalshiCandle is one period, as Kalshi describes it.
//
// Every price is a decimal string in dollars, which for an event contract is
// the probability: "0.1900" is a nineteen percent chance.
type kalshiCandle struct {
	EndPeriodTs int64 `json:"end_period_ts"`
	// Trade prices. Only open/high/low/close are present when the period
	// actually traded; a quiet period carries `previous_dollars` alone.
	Price struct {
		Open     string `json:"open_dollars"`
		High     string `json:"high_dollars"`
		Low      string `json:"low_dollars"`
		Close    string `json:"close_dollars"`
		Previous string `json:"previous_dollars"`
	} `json:"price"`
	YesBid kalshiBookSide `json:"yes_bid"`
	YesAsk kalshiBookSide `json:"yes_ask"`
	Volume string         `json:"volume_fp"`
}

type kalshiBookSide struct {
	Open  string `json:"open_dollars"`
	High  string `json:"high_dollars"`
	Low   string `json:"low_dollars"`
	Close string `json:"close_dollars"`
}

func (c *Candles) kalshiBatch(ctx context.Context, series, ticker string, period int, from, to time.Time) ([]Candle, error) {
	path := "/series/" + series + "/markets/" + ticker + "/candlesticks"
	query := fmt.Sprintf("start_ts=%d&end_ts=%d&period_interval=%d",
		from.Unix(), to.Unix(), period)

	raw, err := c.Kalshi.Raw(ctx, path, query)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Candlesticks []kalshiCandle `json:"candlesticks"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("kalshi returned something unreadable: %w", err)
	}

	out := make([]Candle, 0, len(resp.Candlesticks))
	for _, k := range resp.Candlesticks {
		if bar, ok := k.bar(); ok {
			out = append(out, bar)
		}
	}
	return out, nil
}

// bar turns one Kalshi period into a candle.
//
// Two cases, and conflating them draws a lie. A period that traded has real
// OHLC and is used as-is. A period that did not trade has no price at all —
// only a book — so it becomes a flat bar at the midpoint, which is where the
// market stood without claiming a trade happened there. Volume stays zero
// either way, so the volume row still distinguishes them.
func (k kalshiCandle) bar() (Candle, bool) {
	if k.EndPeriodTs <= 0 {
		return Candle{}, false
	}
	volume, _ := parseDollars(k.Volume)
	bar := Candle{Ts: k.EndPeriodTs * int64(time.Second), V: volume}

	open, hasOpen := parseDollars(k.Price.Open)
	high, hasHigh := parseDollars(k.Price.High)
	low, hasLow := parseDollars(k.Price.Low)
	closed, hasClose := parseDollars(k.Price.Close)

	if hasOpen && hasHigh && hasLow && hasClose {
		bar.O, bar.H, bar.L, bar.C = open, high, low, closed
		return bar, true
	}

	// No trades. The midpoint of the closing book is the honest answer; if
	// there is no book either, the last trade before this period is.
	bid, hasBid := parseDollars(k.YesBid.Close)
	ask, hasAsk := parseDollars(k.YesAsk.Close)
	switch {
	case hasBid && hasAsk && ask > 0:
		mid := (bid + ask) / 2
		bar.O, bar.H, bar.L, bar.C = mid, mid, mid, mid
	default:
		previous, hasPrevious := parseDollars(k.Price.Previous)
		if !hasPrevious {
			return Candle{}, false
		}
		bar.O, bar.H, bar.L, bar.C = previous, previous, previous, previous
	}
	return bar, true
}
