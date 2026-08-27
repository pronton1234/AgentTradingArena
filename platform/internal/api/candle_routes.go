package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/universe"
)

// Bars for the chart.
//
// One endpoint, every market, same shape — which is the point. The Live page
// draws crypto and equities with the same component, and a chart that behaved
// differently per market would be a chart nobody could read quickly.

func (s *Server) registerCandleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/candles/{symbol}", s.candles)
	mux.HandleFunc("GET /api/search", s.searchInstruments)
	mux.HandleFunc("GET /api/events/{ticker}", s.eventMarket)
	mux.HandleFunc("GET /api/universes", s.universes)
}

// ranges the UI offers, and how far back each reaches.
var namedRanges = map[string]time.Duration{
	"1d":  24 * time.Hour,
	"5d":  5 * 24 * time.Hour,
	"1mo": 30 * 24 * time.Hour,
	"3mo": 90 * 24 * time.Hour,
	"6mo": 180 * 24 * time.Hour,
	"1y":  365 * 24 * time.Hour,
	"5y":  5 * 365 * 24 * time.Hour,
	"max": 20 * 365 * 24 * time.Hour,
	// "all" is what the UI calls it for an event contract, where the window is
	// then clamped to the day the contract listed. Same duration as max; a
	// different word because "20 years of history" is not what somebody asking
	// for all of a three-week market means.
	"all": 20 * 365 * 24 * time.Hour,
}

func (s *Server) candles(w http.ResponseWriter, r *http.Request) {
	if s.Candles == nil {
		writeError(w, http.StatusNotImplemented, "market data is not configured here")
		return
	}

	symbol := strings.ToUpper(strings.TrimSpace(r.PathValue("symbol")))
	interval := marketdata.Interval(strings.ToLower(r.URL.Query().Get("interval")))
	if interval == "" {
		interval = marketdata.OneDay
	}

	to := time.Now()
	from := to.Add(-30 * 24 * time.Hour)

	if named := strings.ToLower(r.URL.Query().Get("range")); named != "" {
		span, ok := namedRanges[named]
		if !ok {
			writeError(w, http.StatusBadRequest, "unknown range")
			return
		}
		from = to.Add(-span)
	}
	// Explicit bounds win over a named range, so the chart can ask for exactly
	// the window it is panning to.
	if raw := r.URL.Query().Get("from"); raw != "" {
		if ns, err := strconv.ParseInt(raw, 10, 64); err == nil {
			from = time.Unix(0, ns)
		}
	}
	if raw := r.URL.Query().Get("to"); raw != "" {
		if ns, err := strconv.ParseInt(raw, 10, 64); err == nil {
			to = time.Unix(0, ns)
		}
	}

	ctx, cancel := contextWithTimeout(r, 45*time.Second)
	defer cancel()

	// The class hint comes from the search result the user picked, so a symbol
	// the catalog has never seen still charts correctly.
	hint := model.AssetClass(strings.ToLower(r.URL.Query().Get("class")))
	set, err := s.Candles.GetWithClass(ctx, symbol, hint, interval, from, to)
	if err != nil {
		// A symbol we do not follow, or a resolution that does not exist for
		// it, is the caller asking for something impossible rather than a
		// server fault.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Bars that have closed never change. The forming one does, which is why
	// this is short rather than absent — the UI overlays the live price on the
	// last bar anyway.
	w.Header().Set("Cache-Control", "public, max-age=20")
	writeJSON(w, http.StatusOK, set)
}

// searchInstruments finds something to trade, across every venue at once.
//
// One query, three sources. Somebody typing "tesla" or "doge" or "election"
// should not have to pick a market first.
func (s *Server) searchInstruments(w http.ResponseWriter, r *http.Request) {
	if s.Search == nil {
		writeError(w, http.StatusNotImplemented, "search is not configured here")
		return
	}
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(term) < 1 {
		writeJSON(w, http.StatusOK, map[string]any{"matches": []any{}})
		return
	}
	if len(term) > 64 {
		term = term[:64]
	}

	ctx, cancel := contextWithTimeout(r, 20*time.Second)
	defer cancel()

	matches := s.Search.Query(ctx, term, intQuery(r, "limit", 24))
	if matches == nil {
		matches = []marketdata.Match{}
	}
	// Short: new listings appear rarely, and a person refining a query types
	// several characters a second.
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, http.StatusOK, map[string]any{"matches": matches})
}

// eventMarket describes one prediction market and the question it answers.
//
// Separate from /api/candles because it answers a different question. A chart
// endpoint returns a price series; this returns what the contract is about, the
// other outcomes of the same event, and the rules that decide it — none of
// which fits in a bar.
func (s *Server) eventMarket(w http.ResponseWriter, r *http.Request) {
	if s.Kalshi == nil {
		writeError(w, http.StatusNotImplemented, "prediction markets are not configured here")
		return
	}
	ticker := strings.ToUpper(strings.TrimSpace(r.PathValue("ticker")))
	if ticker == "" {
		writeError(w, http.StatusBadRequest, "which market?")
		return
	}

	detail, err := s.Kalshi.EventDetail(r.Context(), ticker)
	if err != nil {
		s.Log.Info("event market lookup failed", "ticker", ticker, "err", err)
		writeError(w, http.StatusNotFound, "no such prediction market")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// universes lists the pools an agent can be asked to choose from.
//
// Public and uncached-by-user: the lists are compiled into the binary, so this
// is a constant. It carries each list's date because membership is a dated
// snapshot rather than a live index feed, and a picker that hides that invites
// somebody to mistake one for the other.
func (s *Server) universes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"universes": universe.List()})
}
