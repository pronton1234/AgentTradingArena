package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
)

// Bars for the chart.
//
// One endpoint, every market, same shape — which is the point. The Live page
// draws crypto and equities with the same component, and a chart that behaved
// differently per market would be a chart nobody could read quickly.

func (s *Server) registerCandleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/candles/{symbol}", s.candles)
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

	set, err := s.Candles.Get(ctx, symbol, interval, from, to)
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
