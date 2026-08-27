package marketdata

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Kalshi reads live prices from the regulated event-contract exchange.
//
// **Market data only.** No order-placement path exists in this file or anywhere
// downstream of it. Kalshi orders are real-money trades on a real exchange; the
// arena reads their prices and simulates every fill inside its own engine, so
// what the agents trade is paper against real quotes.
//
// A binary contract's price *is* the market's implied probability, which makes
// these instruments structurally different from a price series: they settle to
// exactly 0 or 1, so the downside is bounded and knowable in advance. The
// engine models that with Settlement=Binary and the event agent sizes with
// fractional Kelly on the difference between its estimate and the quote.
type Kalshi struct {
	BaseURL string
	KeyID   string
	Key     *rsa.PrivateKey
	Log     *slog.Logger
	Client  *http.Client

	// How many markets to follow, chosen by liquidity.
	MaxMarkets int
	// How often to refresh quotes.
	Interval time.Duration

	mu      sync.RWMutex
	tickers []string
	titles  map[string]string
	expiry  map[string]int64

	// The searchable open book, refreshed on a timer rather than per keystroke.
	searchIndex  []searchEntry
	indexFetched time.Time
	// Held for the duration of a walk, so only one ever runs.
	refreshMu sync.Mutex
}

// LoadPrivateKey reads an RSA key from a PEM file.
//
// The path comes from configuration and points outside the repository by
// default. A private key inside a git working tree is one `git add -A` away
// from being published.
func LoadPrivateKey(path string) (*rsa.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading the Kalshi key at %s: %w", path, err)
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
		// Not fatal, but worth saying out loud.
		slog.Warn("Kalshi private key is readable by other users", "path", path, "mode", info.Mode().Perm())
	}

	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("%s does not contain a PEM block", path)
	}
	// Accept both PKCS#1 ("BEGIN RSA PRIVATE KEY") and PKCS#8 ("BEGIN PRIVATE
	// KEY"); Kalshi's dashboard has emitted both over time.
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parsing the Kalshi key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("the Kalshi key is %T, not RSA", parsed)
	}
	return key, nil
}

func NewKalshi(baseURL, keyID string, key *rsa.PrivateKey, log *slog.Logger) *Kalshi {
	return &Kalshi{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		KeyID:      keyID,
		Key:        key,
		Log:        log,
		Client:     &http.Client{Timeout: 20 * time.Second},
		MaxMarkets: 4,
		Interval:   20 * time.Second,
		titles:     map[string]string{},
		expiry:     map[string]int64{},
	}
}

func (k *Kalshi) Name() string { return "kalshi" }

func (k *Kalshi) Symbols() []string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return append([]string(nil), k.tickers...)
}

// Instruments describes the markets currently being followed, for the catalog.
func (k *Kalshi) Instruments() []model.Instrument {
	k.mu.RLock()
	defer k.mu.RUnlock()
	out := make([]model.Instrument, 0, len(k.tickers))
	for _, t := range k.tickers {
		out = append(out, model.Instrument{
			Symbol: t, Class: model.ClassEvent, Settlement: model.SettlementBinary,
			Venue: "KALSHI", TickSize: 0.01, LotSize: 1, QuoteCcy: "USD",
			Expiry: k.expiry[t], EventTitle: k.titles[t],
			// You cannot short a YES contract; you buy NO instead. Modelling
			// that as "not shortable" keeps the risk gate honest.
			Shortable: false, Source: "kalshi",
		})
	}
	return out
}

// sign builds Kalshi's authentication headers.
//
// The signature covers timestamp + method + path (without the query string),
// RSA-PSS over SHA-256. Getting the signed string wrong produces a 401 that
// says nothing about which part was wrong, so the construction is kept in one
// obvious place.
func (k *Kalshi) sign(req *http.Request, path string) error {
	// A nil key reaches rsa.SignPSS and segfaults the process. It should not
	// happen — NewKalshi is only called after a key loads — but "should not
	// happen" is a poor reason for the whole platform to die rather than log a
	// line about its own configuration.
	if k.Key == nil {
		return fmt.Errorf("no Kalshi private key is loaded, so nothing can be signed")
	}

	timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	message := timestamp + req.Method + path

	hashed := crypto.SHA256.New()
	hashed.Write([]byte(message))
	digest := hashed.Sum(nil)

	signature, err := rsa.SignPSS(rand.Reader, k.Key, crypto.SHA256, digest, &rsa.PSSOptions{
		SaltLength: rsa.PSSSaltLengthEqualsHash,
		Hash:       crypto.SHA256,
	})
	if err != nil {
		return fmt.Errorf("signing the Kalshi request: %w", err)
	}

	req.Header.Set("KALSHI-ACCESS-KEY", k.KeyID)
	req.Header.Set("KALSHI-ACCESS-TIMESTAMP", timestamp)
	req.Header.Set("KALSHI-ACCESS-SIGNATURE", base64.StdEncoding.EncodeToString(signature))
	req.Header.Set("Accept", "application/json")
	return nil
}

func (k *Kalshi) get(ctx context.Context, path, query string, out any) error {
	url := k.BaseURL + path
	if query != "" {
		url += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// Sign the path as it appears after the host, including the API prefix but
	// excluding the query string.
	if err := k.sign(req, pathOf(k.BaseURL)+path); err != nil {
		return err
	}

	resp, err := k.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("kalshi %s: HTTP %d: %s", path, resp.StatusCode, truncate(string(body), 300))
	}
	return json.Unmarshal(body, out)
}

type kalshiMarketsResponse struct {
	Markets []kalshiMarket `json:"markets"`
	Cursor  string         `json:"cursor"`
}

// kalshiEventsResponse is how tradable markets are actually discovered.
//
// The bulk /markets listing returns thousands of multivariate combination
// shards with unpopulated quote fields — it is not a useful view of "what can I
// trade". Nesting markets under /events returns the real contracts with live
// two-sided quotes, which is what this feed needs.
type kalshiEventsResponse struct {
	Events []struct {
		EventTicker  string         `json:"event_ticker"`
		SeriesTicker string         `json:"series_ticker"`
		Title        string         `json:"title"`
		Markets      []kalshiMarket `json:"markets"`
	} `json:"events"`
	Cursor string `json:"cursor"`
}

// kalshiMarket decodes both shapes of the market object.
//
// Kalshi migrated from integer cents (`yes_bid`) to dollar-denominated strings
// (`yes_bid_dollars`) and from integer counts to `_fp` fixed-point strings.
// Both are decoded and the newer fields win, so the client keeps working across
// the change rather than silently reading zeros — which is exactly how this
// first failed: every quote parsed as 0 and the feed reported "no suitable
// markets" while the API was returning a hundred of them.
type kalshiMarket struct {
	Ticker    string `json:"ticker"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle"`
	YesSubmit string `json:"yes_sub_title"`
	Status    string `json:"status"`
	CloseTime string `json:"close_time"`

	// Current shape: decimal strings in dollars.
	YesBidDollars   string `json:"yes_bid_dollars"`
	YesAskDollars   string `json:"yes_ask_dollars"`
	LastPriceDollar string `json:"last_price_dollars"`
	Volume24HFP     string `json:"volume_24h_fp"`
	VolumeFP        string `json:"volume_fp"`
	LiquidityDollar string `json:"liquidity_dollars"`

	// Legacy shape: integer cents and counts.
	YesBid    int   `json:"yes_bid"`
	YesAsk    int   `json:"yes_ask"`
	LastPrice int   `json:"last_price"`
	Volume24H int64 `json:"volume_24h"`

	// Multivariate combination shards are synthetic bundles of other markets.
	// They are numerous, illiquid and not what a human means by "a prediction
	// market", so the feed skips them.
	IsProvisional bool   `json:"is_provisional"`
	MarketType    string `json:"market_type"`
	Result        string `json:"result"`

	// Only present on the single-market endpoint, and only interesting there:
	// the event this belongs to, when it opened, how it resolves.
	EventTicker    string `json:"event_ticker"`
	OpenTime       string `json:"open_time"`
	OpenInterestFP string `json:"open_interest_fp"`
	RulesPrimary   string `json:"rules_primary"`
}

// yesBid, yesAsk and lastPrice normalize to probability space [0, 1].
func (m kalshiMarket) yesBid() float64 {
	if v, ok := parseDollars(m.YesBidDollars); ok {
		return v
	}
	return float64(m.YesBid) / 100.0
}

func (m kalshiMarket) yesAsk() float64 {
	if v, ok := parseDollars(m.YesAskDollars); ok {
		return v
	}
	return float64(m.YesAsk) / 100.0
}

func (m kalshiMarket) lastPrice() float64 {
	if v, ok := parseDollars(m.LastPriceDollar); ok {
		return v
	}
	return float64(m.LastPrice) / 100.0
}

func (m kalshiMarket) volume24h() float64 {
	if v, ok := parseDollars(m.Volume24HFP); ok {
		return v
	}
	if v, ok := parseDollars(m.VolumeFP); ok {
		return v
	}
	return float64(m.Volume24H)
}

func (m kalshiMarket) displayTitle() string {
	title := m.Title
	sub := m.Subtitle
	if sub == "" {
		sub = m.YesSubmit
	}
	if sub != "" {
		title += " — " + sub
	}
	return title
}

// parseDollars reads a decimal string, reporting whether it was present.
func parseDollars(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// Discover picks the most liquid open markets to follow.
//
// Walks a few pages of events with their markets nested, rather than the bulk
// markets listing, because only the nested form carries live quotes.
func (k *Kalshi) Discover(ctx context.Context) error {
	var candidates []kalshiMarket
	cursor := ""
	for page := 0; page < 4; page++ {
		query := "limit=200&status=open&with_nested_markets=true"
		if cursor != "" {
			query += "&cursor=" + cursor
		}
		var resp kalshiEventsResponse
		if err := k.get(ctx, "/events", query, &resp); err != nil {
			return err
		}
		for _, event := range resp.Events {
			for _, m := range event.Markets {
				if m.Title == "" {
					m.Title = event.Title
				}
				candidates = append(candidates, m)
			}
		}
		cursor = resp.Cursor
		if cursor == "" || len(resp.Events) == 0 {
			break
		}
	}

	// Rank by 24-hour volume, and skip anything priced at the extremes: a
	// contract at 2 cents has no room to be profitably wrong about, and its
	// spread eats any edge.
	best := make([]kalshiMarket, 0, len(candidates))
	for _, m := range candidates {
		if m.Status != "active" && m.Status != "open" {
			continue
		}
		// Multivariate combination shards are synthetic bundles, thin and
		// numerous. They are not what anyone means by a prediction market.
		if m.IsProvisional || strings.HasPrefix(m.Ticker, "KXMVE") {
			continue
		}
		bid, ask := m.yesBid(), m.yesAsk()
		if bid <= 0 || ask <= 0 || bid >= ask {
			continue
		}
		mid := (bid + ask) / 2
		// Skip contracts priced at the extremes: at 2 cents there is little
		// room to be profitably wrong, and the spread there eats any edge.
		if mid < 0.08 || mid > 0.92 {
			continue
		}
		best = append(best, m)
	}
	sort.Slice(best, func(i, j int) bool {
		return best[i].volume24h() > best[j].volume24h()
	})
	if len(best) > k.MaxMarkets {
		best = best[:k.MaxMarkets]
	}

	k.mu.Lock()
	k.tickers = k.tickers[:0]
	for _, m := range best {
		k.tickers = append(k.tickers, m.Ticker)
		k.titles[m.Ticker] = m.displayTitle()
		if t, err := time.Parse(time.RFC3339, m.CloseTime); err == nil {
			k.expiry[m.Ticker] = t.UnixNano()
		}
	}
	followed := append([]string(nil), k.tickers...)
	k.mu.Unlock()

	k.Log.Info("kalshi markets selected", "count", len(followed), "tickers", followed)
	if len(followed) == 0 {
		return fmt.Errorf("no tradable Kalshi markets found (scanned %d contracts; all were "+
			"unquoted, combination shards, or priced outside 8-92%%)", len(candidates))
	}
	return nil
}

func (k *Kalshi) Run(ctx context.Context, out chan<- model.Tick) error {
	if len(k.Symbols()) == 0 {
		if err := k.Discover(ctx); err != nil {
			return err
		}
	}

	ticker := time.NewTicker(k.Interval)
	defer ticker.Stop()
	// Re-discover occasionally: event markets resolve and close, and a feed
	// pinned to a resolved market publishes nothing.
	rediscover := time.NewTicker(30 * time.Minute)
	defer rediscover.Stop()

	k.poll(ctx, out)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			k.poll(ctx, out)
		case <-rediscover.C:
			if err := k.Discover(ctx); err != nil {
				k.Log.Warn("kalshi rediscovery failed", "err", err)
			}
		}
	}
}

func (k *Kalshi) poll(ctx context.Context, out chan<- model.Tick) {
	for _, ticker := range k.Symbols() {
		var resp struct {
			Market kalshiMarket `json:"market"`
		}
		if err := k.get(ctx, "/markets/"+ticker, "", &resp); err != nil {
			k.Log.Debug("kalshi quote failed", "ticker", ticker, "err", err)
			continue
		}
		m := resp.Market

		bid, ask, last := m.yesBid(), m.yesAsk(), m.lastPrice()
		if last <= 0 {
			last = (bid + ask) / 2
		}
		if bid <= 0 || ask <= 0 || bid >= ask {
			continue
		}

		send(ctx, out, model.Tick{
			Symbol: ticker,
			TsNano: time.Now().UnixNano(),
			Bid:    bid,
			Ask:    ask,
			Last:   last,
			Volume: m.volume24h(),
			Open:   m.Status == "active" || m.Status == "open",
		})
	}
}

// Resolution reports whether a market has settled and which way.
type Resolution struct {
	Ticker   string
	Resolved bool
	Yes      bool
}

// CheckResolutions polls followed markets for settlement, so the engine can pay
// out binary positions.
func (k *Kalshi) CheckResolutions(ctx context.Context) []Resolution {
	var out []Resolution
	for _, ticker := range k.Symbols() {
		var resp struct {
			Market kalshiMarket `json:"market"`
		}
		if err := k.get(ctx, "/markets/"+ticker, "", &resp); err != nil {
			continue
		}
		m := resp.Market
		if m.Status == "settled" || m.Status == "finalized" || m.Result != "" {
			out = append(out, Resolution{
				Ticker:   ticker,
				Resolved: true,
				Yes:      strings.EqualFold(m.Result, "yes"),
			})
		}
	}
	return out
}

// Title returns the human-readable question behind a ticker.
func (k *Kalshi) Title(ticker string) string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.titles[ticker]
}

func pathOf(baseURL string) string {
	i := strings.Index(baseURL, "://")
	if i < 0 {
		return baseURL
	}
	rest := baseURL[i+3:]
	j := strings.Index(rest, "/")
	if j < 0 {
		return ""
	}
	return rest[j:]
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// SearchOpen finds open contracts whose title or ticker mentions a term.
//
// Kalshi has no search endpoint, so this filters the open events it already
// walks for discovery. That is a real constraint rather than a shortcut: the
// events listing is the only view that carries live two-sided quotes, and a
// contract without a quote is one nobody can trade.
//
// Returns Match values so the caller does not need to know anything about
// Kalshi's shape.
// searchEntry is one open contract, flattened for matching.
type searchEntry struct {
	Ticker string
	Label  string
	Detail string
	// Everything matchable, lowercased once at index time rather than on every
	// keystroke against every contract.
	Haystack string
	// For ordering: a contract closing sooner is usually the one meant.
	Closes int64
}

// indexTTL is how long the open-market index stays fresh.
//
// Contracts list and settle continuously but not quickly, and a full walk is
// forty signed requests. Ten minutes keeps search current without turning the
// search box into a load generator.
const indexTTL = 10 * time.Minute

// indexMaxPages bounds a full walk.
//
// Kalshi's open book is thousands of contracts across tens of pages. This is
// generous enough to cover it and finite enough that a runaway cursor cannot
// spin forever.
const indexMaxPages = 60

// SearchOpen finds open contracts matching a term.
//
// It searches a cached index of the whole open book rather than walking the
// API per keystroke. The previous version scanned two pages and stopped at the
// first twenty hits, which meant whether a market was findable depended on
// where it happened to sit in an unordered listing — "fed" worked and
// "president" did not, for no reason a person could see.
func (k *Kalshi) SearchOpen(ctx context.Context, term string) []Match {
	if k == nil {
		return nil
	}
	term = strings.ToLower(strings.TrimSpace(term))
	if term == "" {
		return nil
	}

	entries := k.index(ctx)

	type scored struct {
		match Match
		rank  int
		close int64
	}
	var hits []scored
	for _, e := range entries {
		rank := -1
		switch {
		case strings.EqualFold(e.Ticker, term):
			rank = 0
		case strings.HasPrefix(strings.ToLower(e.Ticker), term):
			rank = 1
		case strings.HasPrefix(strings.ToLower(e.Label), term):
			rank = 2
		case strings.Contains(e.Haystack, term):
			rank = 3
		}
		if rank < 0 {
			continue
		}
		hits = append(hits, scored{
			match: Match{Symbol: e.Ticker, Name: e.Label, Detail: e.Detail},
			rank:  rank,
			close: e.Closes,
		})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].rank != hits[j].rank {
			return hits[i].rank < hits[j].rank
		}
		// Same quality of match: the one settling soonest is the live question.
		if hits[i].close != hits[j].close {
			return hits[i].close < hits[j].close
		}
		return hits[i].match.Symbol < hits[j].match.Symbol
	})

	out := make([]Match, 0, 20)
	for _, h := range hits {
		if len(out) >= 20 {
			break
		}
		out = append(out, h.match)
	}
	return out
}

// WarmSearchIndex builds the open-book index in the background.
//
// Called at start-up so the first person to type in the search box does not pay
// for the walk. Without it, that first search takes about twelve seconds and
// looks broken; every one after it is instant.
func (k *Kalshi) WarmSearchIndex(ctx context.Context) {
	if k == nil {
		return
	}
	go func() {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		k.buildOnce(bg)
	}()
}

// index returns the cached open book, refreshing it when stale.
//
// A stale index is served immediately while a refresh runs behind it: a search
// box that blocks for a full walk is a search box nobody finishes typing into.
// Only a caller with nothing cached at all waits, and then only one of them
// does the walking.
func (k *Kalshi) index(ctx context.Context) []searchEntry {
	k.mu.RLock()
	entries, fetched := k.searchIndex, k.indexFetched
	k.mu.RUnlock()

	if entries != nil && time.Since(fetched) < indexTTL {
		return entries
	}

	if entries != nil {
		// Stale but usable. Refresh behind it, and only if nobody else already
		// is — TryLock is what keeps a burst of keystrokes from starting a
		// burst of walks.
		if k.refreshMu.TryLock() {
			go func() {
				defer k.refreshMu.Unlock()
				bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
				defer cancel()
				k.refreshIndex(bg)
			}()
		}
		return entries
	}

	return k.buildOnce(ctx)
}

// buildOnce walks the book, or waits for whoever is already walking it.
//
// Without this, start-up warming and the first search both walk the whole book
// at once: twice the signed requests, twice the time, for one index.
func (k *Kalshi) buildOnce(ctx context.Context) []searchEntry {
	k.refreshMu.Lock()
	defer k.refreshMu.Unlock()

	// Somebody may have finished building it while this call waited for the
	// lock, in which case there is nothing left to do.
	k.mu.RLock()
	entries := k.searchIndex
	k.mu.RUnlock()
	if entries != nil {
		return entries
	}
	return k.refreshIndex(ctx)
}

// refreshIndex walks the whole open book and replaces the index.
func (k *Kalshi) refreshIndex(ctx context.Context) []searchEntry {
	var entries []searchEntry
	seen := map[string]bool{}
	cursor := ""

	for page := 0; page < indexMaxPages; page++ {
		query := "limit=200&status=open&with_nested_markets=true"
		if cursor != "" {
			query += "&cursor=" + cursor
		}
		var resp kalshiEventsResponse
		if err := k.get(ctx, "/events", query, &resp); err != nil {
			// Keep what was collected. A partial index finds most things; an
			// empty one finds nothing and looks like the feature is broken.
			break
		}
		for _, event := range resp.Events {
			for _, m := range event.Markets {
				// Combination shards are synthetic bundles of other markets:
				// numerous, illiquid, and not what anyone means when they
				// search for a prediction market.
				if m.IsProvisional || strings.HasPrefix(m.Ticker, "KXMVE") {
					continue
				}
				if seen[m.Ticker] {
					continue
				}
				seen[m.Ticker] = true

				title := m.Title
				if title == "" {
					title = event.Title
				}
				label := title
				if m.YesSubmit != "" {
					label = title + " — " + m.YesSubmit
				}
				var closes int64
				if t, err := time.Parse(time.RFC3339, m.CloseTime); err == nil {
					closes = t.Unix()
				}
				entries = append(entries, searchEntry{
					Ticker: m.Ticker,
					Label:  label,
					Detail: closesOn(m.CloseTime),
					Haystack: strings.ToLower(
						m.Ticker + " " + title + " " + m.Subtitle + " " + m.YesSubmit + " " + event.Title),
					Closes: closes,
				})
			}
		}
		cursor = resp.Cursor
		if cursor == "" || len(resp.Events) == 0 {
			break
		}
	}

	if len(entries) == 0 {
		// Do not install an empty index over a working one.
		k.mu.Lock()
		existing := k.searchIndex
		k.mu.Unlock()
		return existing
	}

	k.mu.Lock()
	k.searchIndex = entries
	k.indexFetched = time.Now()
	k.mu.Unlock()
	k.Log.Info("kalshi search index built", "contracts", len(entries))
	return entries
}

// closesOn renders a contract's close date, which is the thing that makes one
// prediction market different from another with the same title.
func closesOn(raw string) string {
	if raw == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return ""
	}
	return "closes " + t.Format("2 Jan 2006")
}

// Raw performs a signed GET and returns the body unparsed.
//
// The typed helpers cover what the feed needs; this exists for the candle
// provider, which reads a different response shape, and for probing the API
// when its documentation and its behaviour disagree.
func (k *Kalshi) Raw(ctx context.Context, path, query string) ([]byte, error) {
	var out json.RawMessage
	if err := k.get(ctx, path, query, &out); err != nil {
		return nil, err
	}
	return out, nil
}
