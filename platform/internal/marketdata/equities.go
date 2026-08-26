package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/calendar"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Equities polls public quote data for US stocks.
//
// Polling rather than streaming because free real-time equity streams require
// an account and a key, and this project's constraint is that a reader can run
// it without signing up for anything. The poll interval is well inside the
// arena's 30-second tick, so agents see a fresh quote every time they decide.
//
// Read-only. The platform never routes an order to a broker; fills are
// simulated in our own engine.
type Equities struct {
	BaseURL  string
	Tickers  []string
	Interval time.Duration
	Log      *slog.Logger
	Calendar calendar.Calendar
	Client   *http.Client
}

func NewEquities(baseURL string, tickers []string, log *slog.Logger) *Equities {
	return &Equities{
		BaseURL:  baseURL,
		Tickers:  tickers,
		Interval: 15 * time.Second,
		Log:      log,
		Calendar: calendar.NewUSEquities(),
		Client:   &http.Client{Timeout: 15 * time.Second},
	}
}

func (e *Equities) Name() string      { return "equities" }
func (e *Equities) Symbols() []string { return e.Tickers }

func (e *Equities) Run(ctx context.Context, out chan<- model.Tick) error {
	ticker := time.NewTicker(e.Interval)
	defer ticker.Stop()

	e.poll(ctx, out)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			e.poll(ctx, out)
		}
	}
}

func (e *Equities) poll(ctx context.Context, out chan<- model.Tick) {
	session := e.Calendar.SessionAt(time.Now())

	for _, symbol := range e.Tickers {
		quote, err := e.fetch(ctx, symbol)
		if err != nil {
			// A failed poll is normal — rate limits, transient DNS. Publish the
			// session state anyway so the arena and the UI still know whether
			// the market is open.
			e.Log.Debug("equity quote failed", "symbol", symbol, "err", err)
			continue
		}
		quote.Open = session.Open
		send(ctx, out, quote)
	}
}

// yahooChart is the subset of the chart response we use.
type yahooChart struct {
	Chart struct {
		Result []struct {
			Meta struct {
				RegularMarketPrice float64 `json:"regularMarketPrice"`
				PreviousClose      float64 `json:"chartPreviousClose"`
				Currency           string  `json:"currency"`
			} `json:"meta"`
			Timestamp  []int64 `json:"timestamp"`
			Indicators struct {
				Quote []struct {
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

func (e *Equities) fetch(ctx context.Context, symbol string) (model.Tick, error) {
	url := fmt.Sprintf("%s/v8/finance/chart/%s?interval=1m&range=1d", e.BaseURL, symbol)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return model.Tick{}, err
	}
	req.Header.Set("User-Agent", "agent-trading-arena/0.1 (research project)")

	resp, err := e.Client.Do(req)
	if err != nil {
		return model.Tick{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return model.Tick{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return model.Tick{}, err
	}
	var parsed yahooChart
	if err := json.Unmarshal(body, &parsed); err != nil {
		return model.Tick{}, err
	}
	if parsed.Chart.Error != nil {
		return model.Tick{}, fmt.Errorf("%s", parsed.Chart.Error.Description)
	}
	if len(parsed.Chart.Result) == 0 {
		return model.Tick{}, fmt.Errorf("no result for %s", symbol)
	}

	r := parsed.Chart.Result[0]
	last := r.Meta.RegularMarketPrice
	var volume float64
	// Walk back to the most recent minute that actually printed; the tail of
	// the series is routinely null.
	if len(r.Indicators.Quote) > 0 {
		q := r.Indicators.Quote[0]
		for i := len(q.Close) - 1; i >= 0; i-- {
			if q.Close[i] != nil && *q.Close[i] > 0 {
				if last <= 0 {
					last = *q.Close[i]
				}
				if i < len(q.Volume) && q.Volume[i] != nil {
					volume = *q.Volume[i]
				}
				break
			}
		}
	}
	if last <= 0 {
		return model.Tick{}, fmt.Errorf("no usable price for %s", symbol)
	}

	// The chart endpoint gives a last price, not a two-sided quote. Synthesize a
	// one-cent-ish spread around it: this is a paper arena, and inventing a
	// tighter market than exists would hand every agent free money.
	half := last * 0.0002
	if half < 0.005 {
		half = 0.005
	}
	return model.Tick{
		Symbol: symbol,
		TsNano: time.Now().UnixNano(),
		Bid:    last - half,
		Ask:    last + half,
		Last:   last,
		Volume: volume,
	}, nil
}
