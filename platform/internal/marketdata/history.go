package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// History downloads and caches historical bars as CSV files the Rust engine
// replays directly.
//
// Files are cached on disk and reused, because the free sources this project
// targets are rate limited and because a backtest should be reproducible: the
// same session id run twice should read the same bytes.
type History struct {
	DataDir string
	Client  *http.Client
	Catalog *Catalog
	Log     *slog.Logger
	// How long a cached file is considered fresh.
	MaxAge time.Duration
	// Where daily equity bars come from. Empty means Yahoo. Overridable so a
	// test can point it at a stub rather than the internet.
	EquityHistoryURL string

	mu       sync.Mutex
	inflight map[string]*sync.Once
}

func NewHistory(dataDir string, catalog *Catalog, log *slog.Logger) *History {
	return &History{
		DataDir:  dataDir,
		Catalog:  catalog,
		Log:      log,
		MaxAge:   12 * time.Hour,
		Client:   &http.Client{Timeout: 60 * time.Second},
		inflight: map[string]*sync.Once{},
	}
}

// ResolveHistory returns a local CSV path for a symbol, downloading it if the
// cache is missing or stale.
func (h *History) ResolveHistory(ctx context.Context, symbol, interval string) (string, string, error) {
	class, err := h.Catalog.ClassOf(symbol)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(h.DataDir, 0o755); err != nil {
		return "", "", fmt.Errorf("creating %s: %w", h.DataDir, err)
	}

	path := filepath.Join(h.DataDir, fmt.Sprintf("%s-%s.csv", sanitize(symbol), interval))

	if IsSynthetic(symbol) {
		if !h.fresh(path) {
			if err := writeSyntheticCSV(path, symbol, interval); err != nil {
				return "", "", err
			}
		}
		return path, class, nil
	}

	if h.fresh(path) {
		return path, class, nil
	}

	// The class resolved above, not a second catalog lookup: an unknown symbol
	// has no catalog entry, so re-reading it here produced an empty class and
	// "no historical source configured for  markets".
	instClass := model.AssetClass(class)
	if inst, ok := h.Catalog.Get(symbol); ok {
		instClass = inst.Class
	}
	var fetchErr error
	switch instClass {
	case model.ClassCrypto:
		fetchErr = h.fetchCrypto(ctx, symbol, interval, path)
	case model.ClassEquity:
		fetchErr = h.fetchEquity(ctx, symbol, interval, path)
	default:
		fetchErr = fmt.Errorf("no historical source configured for %s markets", instClass)
	}

	if fetchErr != nil {
		// A stale cache is far better than no data. Only report failure when
		// there is nothing on disk at all.
		if _, statErr := os.Stat(path); statErr == nil {
			h.Log.Warn("using stale cached data", "symbol", symbol, "err", fetchErr)
			return path, class, nil
		}
		return "", "", fetchErr
	}
	return path, class, nil
}

func (h *History) fresh(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		return false
	}
	return time.Since(info.ModTime()) < h.MaxAge
}

// CryptoDataDownload publishes free OHLCV CSVs with no key and no rate limit.
func (h *History) fetchCrypto(ctx context.Context, symbol, interval, dest string) error {
	pair := strings.ReplaceAll(symbol, "-USD", "USDT")
	pair = strings.ReplaceAll(pair, "-", "")
	suffix := map[string]string{"1d": "d", "1h": "1h", "1m": "minute"}[interval]
	if suffix == "" {
		suffix = "d"
	}
	url := fmt.Sprintf("https://www.cryptodatadownload.com/cdd/Binance_%s_%s.csv", pair, suffix)
	return h.download(ctx, url, dest, "open")
}

// fetchEquity pulls daily bars from Yahoo's chart endpoint.
//
// Stooq used to serve this as a CSV with no key, and the code did. It now
// answers with a JavaScript proof-of-work challenge instead — so every equity
// backtest failed, and the failure looked like a broken symbol rather than a
// dead source. Yahoo returns JSON, which is why this converts rather than
// downloading.
func (h *History) fetchEquity(ctx context.Context, symbol, interval, dest string) error {
	if interval != "1d" {
		// Free intraday equity history needs a keyed provider. Saying so beats
		// silently substituting daily bars into an hourly backtest.
		return fmt.Errorf(
			"only daily bars are available for %s without a data subscription (requested %s)",
			symbol, interval)
	}

	url := fmt.Sprintf(
		"%s/v8/finance/chart/%s?range=10y&interval=1d",
		strings.TrimRight(h.EquityBaseURL(), "/"), strings.ToUpper(symbol))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// Yahoo refuses a request without a browser-shaped user agent.
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")

	resp, err := h.Client.Do(req)
	if err != nil {
		return fmt.Errorf("fetching %s: %w", symbol, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching %s: HTTP %d", symbol, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	return writeEquityCSV(raw, dest, symbol)
}

// EquityBaseURL is where daily equity history comes from.
func (h *History) EquityBaseURL() string {
	if h.EquityHistoryURL != "" {
		return h.EquityHistoryURL
	}
	return "https://query1.finance.yahoo.com"
}

// writeEquityCSV converts a chart response into the CSV the engine loads.
func writeEquityCSV(raw []byte, dest, symbol string) error {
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
			Error any `json:"error"`
		} `json:"chart"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("%s: the history source returned something unreadable: %w", symbol, err)
	}
	if len(parsed.Chart.Result) == 0 || len(parsed.Chart.Result[0].Indicators.Quote) == 0 {
		return fmt.Errorf("%s: no history was returned", symbol)
	}

	result := parsed.Chart.Result[0]
	quote := result.Indicators.Quote[0]

	var out strings.Builder
	out.WriteString("Date,Open,High,Low,Close,Volume\n")
	rows := 0
	for i, ts := range result.Timestamp {
		// A holiday or a halt leaves nulls. A bar with no close is not a bar,
		// and carrying one through would put a hole in every indicator that
		// touches it.
		if i >= len(quote.Open) || i >= len(quote.High) || i >= len(quote.Low) ||
			i >= len(quote.Close) || i >= len(quote.Volume) {
			break
		}
		if quote.Open[i] == nil || quote.High[i] == nil || quote.Low[i] == nil ||
			quote.Close[i] == nil || quote.Volume[i] == nil {
			continue
		}
		fmt.Fprintf(&out, "%s,%.4f,%.4f,%.4f,%.4f,%.0f\n",
			time.Unix(ts, 0).UTC().Format("2006-01-02"),
			*quote.Open[i], *quote.High[i], *quote.Low[i], *quote.Close[i], *quote.Volume[i])
		rows++
	}
	if rows < 60 {
		return fmt.Errorf("%s: only %d usable bars came back", symbol, rows)
	}

	// Written to a temporary file and renamed, so a reader never sees a
	// half-written file.
	tmp := dest + ".partial"
	if err := os.WriteFile(tmp, []byte(out.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

// download fetches a CSV, verifies it looks like one, and writes it atomically.
func (h *History) download(ctx context.Context, url, dest, mustContain string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// Some free endpoints refuse requests with no user agent.
	req.Header.Set("User-Agent", "agent-trading-arena/0.1 (research project)")

	resp, err := h.Client.Do(req)
	if err != nil {
		return fmt.Errorf("fetching %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching %s: HTTP %d", url, resp.StatusCode)
	}

	// Cap the read: a redirect to an HTML error page should not fill the disk.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return fmt.Errorf("reading %s: %w", url, err)
	}
	// Free endpoints answer with a 200 and an HTML apology surprisingly often.
	head := strings.ToLower(string(body[:min(len(body), 2048)]))
	if !strings.Contains(head, mustContain) || strings.Contains(head, "<html") {
		return fmt.Errorf("%s did not return CSV data (got %d bytes of something else)", url, len(body))
	}

	// Write to a temporary file and rename, so a partial download can never be
	// read as a complete one by a concurrent backtest.
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	h.Log.Info("cached market data", "url", url, "path", dest, "bytes", len(body))
	return nil
}

// writeSyntheticCSV generates a deterministic price series.
//
// Only ever used for symbols explicitly prefixed SYN-, so a synthetic run is
// always the caller's choice rather than a silent fallback from a failed
// download.
func writeSyntheticCSV(path, symbol, interval string) error {
	step := map[string]time.Duration{
		"1m": time.Minute, "1h": time.Hour, "1d": 24 * time.Hour,
	}[interval]
	if step == 0 {
		step = 24 * time.Hour
	}

	var b strings.Builder
	b.WriteString("Date,Open,High,Low,Close,Volume\n")
	start := time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC)
	// Seed the shape from the symbol so different synthetic symbols are
	// different series, while any one symbol is reproducible.
	seed := 0.0
	for _, r := range symbol {
		seed += float64(r)
	}
	price := 100.0 + math.Mod(seed, 400.0)

	for i := 0; i < 800; i++ {
		t := float64(i)
		drift := 0.0006 * math.Sin(seed/97.0)
		close := price * (1 + drift*t/10) *
			(1 + 0.02*math.Sin((t+seed)/11.0) + 0.008*math.Cos((t+seed)/3.7))
		if close < 0.01 {
			close = 0.01
		}
		spread := close * 0.004
		ts := start.Add(time.Duration(i) * step)
		fmt.Fprintf(&b, "%s,%.4f,%.4f,%.4f,%.4f,%.2f\n",
			ts.Format("2006-01-02 15:04:05"),
			close-spread/2, close+spread, close-spread, close,
			5000+1000*math.Abs(math.Sin(t/5)))
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func sanitize(symbol string) string {
	return strings.NewReplacer("/", "_", "\\", "_", "..", "_", " ", "_").Replace(symbol)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
