// Searching for something to trade.
//
// Three sources behind one query, because a person typing "tesla" or "doge" or
// "election" does not want to pick a market first. Coinbase publishes every
// pair it lists; Yahoo resolves company names to tickers; Kalshi's open events
// carry the contracts people are actually betting on today.
//
// Results are deliberately uniform: whatever comes back can be charted and
// traded by an agent through the same code path, which is the only way the
// rest of the site stays simple.

package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Match is one searchable instrument.
type Match struct {
	Symbol string `json:"symbol"`
	Name   string `json:"name"`
	Class  string `json:"class"`
	Venue  string `json:"venue"`
	// Quote currency for crypto, exchange for equities, close date for events.
	Detail string `json:"detail,omitempty"`
	// Whether bars can be drawn for it. True everywhere now, including
	// prediction markets, whose history reaches back to the day each contract
	// listed.
	Chartable bool `json:"chartable"`
}

// Search finds instruments across every venue.
type Search struct {
	Candles *Candles
	Kalshi  *Kalshi

	mu       sync.RWMutex
	products []Match
	loadedAt time.Time
}

func NewSearch(candles *Candles, kalshi *Kalshi) *Search {
	return &Search{Candles: candles, Kalshi: kalshi}
}

// productTTL is how long the Coinbase product list stays fresh.
//
// New pairs are listed occasionally, not constantly, and the list is 800-odd
// entries — refetching it per keystroke would be absurd.
const productTTL = 6 * time.Hour

// Query returns matches across every source, best first.
func (s *Search) Query(ctx context.Context, term string, limit int) []Match {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil
	}
	if limit <= 0 || limit > 60 {
		limit = 24
	}

	// Each source is asked in parallel: a slow one should not hold up the
	// others, and a failing one should cost only its own results.
	var wg sync.WaitGroup
	var mu sync.Mutex
	var all []Match

	add := func(m []Match) {
		mu.Lock()
		all = append(all, m...)
		mu.Unlock()
	}

	wg.Add(3)
	go func() { defer wg.Done(); add(s.crypto(ctx, term)) }()
	go func() { defer wg.Done(); add(s.equities(ctx, term)) }()
	go func() { defer wg.Done(); add(s.events(ctx, term)) }()
	wg.Wait()

	return rank(all, term, limit)
}

// --- crypto ----------------------------------------------------------------

func (s *Search) crypto(ctx context.Context, term string) []Match {
	products, err := s.cryptoProducts(ctx)
	if err != nil {
		return nil
	}
	upper := strings.ToUpper(term)
	out := make([]Match, 0, 12)
	for _, p := range products {
		if strings.Contains(strings.ToUpper(p.Symbol), upper) ||
			strings.Contains(strings.ToUpper(p.Name), upper) {
			out = append(out, p)
		}
	}
	return out
}

func (s *Search) cryptoProducts(ctx context.Context) ([]Match, error) {
	s.mu.RLock()
	if time.Since(s.loadedAt) < productTTL && len(s.products) > 0 {
		defer s.mu.RUnlock()
		return s.products, nil
	}
	s.mu.RUnlock()

	raw, err := s.Candles.fetch(ctx, s.Candles.CoinbaseBaseURL+"/products", nil)
	if err != nil {
		return nil, err
	}

	var products []struct {
		ID              string `json:"id"`
		BaseCurrency    string `json:"base_currency"`
		QuoteCurrency   string `json:"quote_currency"`
		DisplayName     string `json:"display_name"`
		Status          string `json:"status"`
		TradingDisabled bool   `json:"trading_disabled"`
	}
	if err := json.Unmarshal(raw, &products); err != nil {
		return nil, err
	}

	out := make([]Match, 0, len(products))
	for _, p := range products {
		// Delisted and halted pairs still appear in the listing. Offering one
		// would produce a chart that stops dead partway along.
		if p.Status != "online" || p.TradingDisabled {
			continue
		}
		out = append(out, Match{
			Symbol:    p.ID,
			Name:      p.DisplayName,
			Class:     string(model.ClassCrypto),
			Venue:     "COINBASE",
			Detail:    p.QuoteCurrency,
			Chartable: true,
		})
	}

	s.mu.Lock()
	s.products = out
	s.loadedAt = time.Now()
	s.mu.Unlock()
	return out, nil
}

// --- equities --------------------------------------------------------------

func (s *Search) equities(ctx context.Context, term string) []Match {
	url := fmt.Sprintf("%s/v1/finance/search?q=%s&quotesCount=12&newsCount=0",
		s.Candles.YahooBaseURL, urlEscape(term))

	raw, err := s.Candles.fetch(ctx, url, map[string]string{
		"User-Agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)",
	})
	if err != nil {
		return nil
	}

	var parsed struct {
		Quotes []struct {
			Symbol    string `json:"symbol"`
			ShortName string `json:"shortname"`
			LongName  string `json:"longname"`
			QuoteType string `json:"quoteType"`
			Exchange  string `json:"exchDisp"`
		} `json:"quotes"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}

	out := make([]Match, 0, len(parsed.Quotes))
	for _, q := range parsed.Quotes {
		// Equities and ETFs only. Yahoo also returns futures, options, indices
		// and currencies, none of which this platform can price honestly.
		if q.QuoteType != "EQUITY" && q.QuoteType != "ETF" {
			continue
		}
		name := q.LongName
		if name == "" {
			name = q.ShortName
		}
		out = append(out, Match{
			Symbol:    q.Symbol,
			Name:      name,
			Class:     string(model.ClassEquity),
			Venue:     q.Exchange,
			Detail:    strings.ToLower(q.QuoteType),
			Chartable: true,
		})
	}
	return out
}

// --- prediction markets ----------------------------------------------------

func (s *Search) events(ctx context.Context, term string) []Match {
	if s.Kalshi == nil {
		return nil
	}
	matches := s.Kalshi.SearchOpen(ctx, term)
	out := make([]Match, 0, len(matches))
	for _, m := range matches {
		m.Class = string(model.ClassEvent)
		m.Venue = "KALSHI"
		// Charts back to the day the contract listed. A period that traded
		// shows its trades; a quiet one shows the midpoint of the book.
		m.Chartable = true
		out = append(out, m)
	}
	return out
}

// --- ranking ---------------------------------------------------------------

// rank orders results so the obvious answer is first.
//
// Somebody typing "BTC" means BTC-USD, not BTC-GBP or SBTC-USD. An exact
// symbol match wins, then a prefix, then a quote in the currency most people
// are in, then everything else.
func rank(all []Match, term string, limit int) []Match {
	upper := strings.ToUpper(strings.TrimSpace(term))

	score := func(m Match) int {
		symbol := strings.ToUpper(m.Symbol)
		base := symbol
		if i := strings.Index(symbol, "-"); i > 0 {
			base = symbol[:i]
		}

		switch {
		case symbol == upper:
			return 0
		case base == upper && strings.HasSuffix(symbol, "-USD"):
			return 1
		case base == upper:
			return 2
		case strings.HasPrefix(symbol, upper):
			return 3
		case strings.HasPrefix(strings.ToUpper(m.Name), upper):
			return 4
		default:
			return 5
		}
	}

	sort.SliceStable(all, func(i, j int) bool {
		si, sj := score(all[i]), score(all[j])
		if si != sj {
			return si < sj
		}
		// USD pairs before every other quote currency: a chart in Euros is
		// rarely what somebody searching in English wanted.
		iu := strings.HasSuffix(strings.ToUpper(all[i].Symbol), "-USD")
		ju := strings.HasSuffix(strings.ToUpper(all[j].Symbol), "-USD")
		if iu != ju {
			return iu
		}
		return len(all[i].Symbol) < len(all[j].Symbol)
	})

	seen := map[string]bool{}
	deduped := make([]Match, 0, len(all))
	for _, m := range all {
		key := m.Class + ":" + m.Symbol
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, m)
	}
	return withEveryVenueRepresented(deduped, limit)
}

// reservedPerClass is how many slots a matched venue is guaranteed.
//
// Two, because one looks like an accident and three starts crowding out the
// venue somebody actually meant.
const reservedPerClass = 2

// withEveryVenueRepresented keeps one venue from burying the others.
//
// Ranking alone is not enough across venues. Searching "president" matched
// seven stocks whose names begin with "Presidential" — a coincidence of prefix,
// scored above every election contract, whose titles are questions that merely
// contain the word. The result was a search box that looked like it had no
// prediction markets in it at all.
//
// So each class that matched gets a small guaranteed allocation, taken in order
// of how well its own best result scored, and the rest is filled by rank. A
// search for "BTC" still leads with BTC-USD; a search for a phrase now shows
// the venue that deals in phrases.
func withEveryVenueRepresented(ranked []Match, limit int) []Match {
	if len(ranked) <= limit {
		return ranked
	}

	// Class order follows first appearance, which is already best-score order.
	var order []string
	byClass := map[string][]Match{}
	for _, m := range ranked {
		if _, ok := byClass[m.Class]; !ok {
			order = append(order, m.Class)
		}
		byClass[m.Class] = append(byClass[m.Class], m)
	}
	if len(order) < 2 {
		return ranked[:limit]
	}

	out := make([]Match, 0, limit)
	taken := map[string]int{}
	for _, class := range order {
		for _, m := range byClass[class] {
			if len(out) >= limit || taken[class] >= reservedPerClass {
				break
			}
			out = append(out, m)
			taken[class]++
		}
	}

	// Everything else in plain rank order, skipping what the reservation took.
	used := map[string]bool{}
	for _, m := range out {
		used[m.Class+":"+m.Symbol] = true
	}
	for _, m := range ranked {
		if len(out) >= limit {
			break
		}
		if !used[m.Class+":"+m.Symbol] {
			out = append(out, m)
		}
	}
	return out
}

func urlEscape(s string) string {
	replacer := strings.NewReplacer(" ", "%20", "&", "%26", "?", "%3F", "#", "%23", "+", "%2B")
	return replacer.Replace(s)
}
