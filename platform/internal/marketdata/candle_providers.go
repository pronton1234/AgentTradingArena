package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
