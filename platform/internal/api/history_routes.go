package api

import (
	"encoding/csv"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
)

// maxHistoryBars is the most one callback may return.
//
// The point of the callback is a closer look at a shortlist, not a way to
// reassemble the whole universe one symbol at a time.
const maxHistoryBars = 400

func (s *Server) registerHistoryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/history", func(w http.ResponseWriter, r *http.Request) {
		// Same trust boundary as the model broker: only the sandbox runner may
		// ask, and it presents the shared secret.
		if !s.fromSandbox(r) {
			writeError(w, http.StatusUnauthorized, "not from the sandbox")
			return
		}
		s.agentHistory(w, r)
	})
}

type historyRequest struct {
	Symbol   string `json:"symbol"`
	Interval string `json:"interval"`
	Bars     int    `json:"bars"`
	// AsOf is the moment being decided, in nanoseconds. Required.
	AsOf int64 `json:"as_of"`
}

type historyBar struct {
	Ts     int64   `json:"ts"`
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume float64 `json:"volume"`
}

// agentHistory serves bars to an agent that asked for a closer look.
//
// The whole point of this endpoint is the line it will not cross: no bar at or
// after `as_of` is ever returned. A decision that can see the bar it is
// deciding on is not a decision, and a platform that allows it reports
// backtests, ratings and promotions that are all quietly, plausibly wrong in
// the agent's favour.
//
// The guard is here rather than in the SDK because the SDK runs inside the
// sandbox, which is the thing we do not trust. `as_of` is supplied by the
// platform alongside the code, never by the running agent.
func (s *Server) agentHistory(w http.ResponseWriter, r *http.Request) {
	var req historyRequest
	if decodeJSON(w, r, &req) != nil {
		return
	}

	// No default. "Now" is the one value that would silently return the future
	// during a backtest, so a missing as_of is a refusal rather than a guess.
	if req.AsOf <= 0 {
		writeError(w, http.StatusBadRequest, "as_of is required")
		return
	}

	symbol := strings.ToUpper(strings.TrimSpace(req.Symbol))
	if symbol == "" {
		writeError(w, http.StatusBadRequest, "which symbol?")
		return
	}
	interval := strings.TrimSpace(req.Interval)
	if interval == "" {
		interval = "1d"
	}
	bars := req.Bars
	if bars <= 0 || bars > maxHistoryBars {
		bars = maxHistoryBars
	}

	out, err := readBarsBefore(
		marketdata.BarsPath(s.DataDir, symbol, interval), req.AsOf, bars)
	if err != nil {
		// Not an error worth a 500: a symbol with no cached bars is an ordinary
		// answer to "show me this one", and the agent handles an empty list.
		s.Log.Debug("no cached bars for a history callback",
			"symbol", symbol, "interval", interval, "err", err)
		writeJSON(w, http.StatusOK, map[string]any{"symbol": symbol, "bars": []historyBar{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"symbol": symbol, "bars": out})
}

// readBarsBefore returns the last `limit` bars dated strictly before `asOf`.
//
// Strictly: a bar stamped exactly at the decision's timestamp is the bar being
// decided on, and its close has not happened yet from the agent's point of view.
func readBarsBefore(path string, asOf int64, limit int) ([]historyBar, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	reader := csv.NewReader(f)
	// Date,Open,High,Low,Close,Volume
	reader.FieldsPerRecord = -1

	var out []historyBar
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(row) < 6 || strings.EqualFold(row[0], "Date") {
			continue
		}
		ts, ok := parseBarDate(row[0])
		if !ok || ts >= asOf {
			// Rows are chronological, so the first one at or past the cutoff
			// ends the useful part of the file.
			if ok && ts >= asOf {
				break
			}
			continue
		}

		bar := historyBar{Ts: ts}
		nums := []*float64{&bar.Open, &bar.High, &bar.Low, &bar.Close, &bar.Volume}
		bad := false
		for i, dst := range nums {
			v, err := strconv.ParseFloat(strings.TrimSpace(row[i+1]), 64)
			if err != nil {
				bad = true
				break
			}
			*dst = v
		}
		if bad {
			continue
		}
		out = append(out, bar)
	}

	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	if out == nil {
		out = []historyBar{}
	}
	return out, nil
}

// parseBarDate reads the date column, which is a plain date for daily bars and
// a timestamp for finer ones.
func parseBarDate(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().UnixNano(), true
		}
	}
	// Some sources write a unix timestamp.
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		if n < 1e12 {
			return n * int64(time.Second), true
		}
		return n, true
	}
	return 0, false
}
