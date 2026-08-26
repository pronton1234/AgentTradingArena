// Package api exposes the platform over HTTP.
//
// Routing uses the standard library's method-and-pattern mux — this API has a
// couple of dozen routes, and a framework would add a dependency without adding
// anything. Handlers stay thin: they validate, delegate, and encode.
package api

import (
	"bufio"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/jobs"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

type Server struct {
	Store    store.Store
	Queue    *jobs.Queue
	Catalog  *marketdata.Catalog
	Log      *slog.Logger
	AgentURL string
	// Origins allowed to call the API from a browser.
	CORSOrigins []string
	// Set by the arena once it is running; nil when no live session exists.
	Arena ArenaHandle
	// Handles WebSocket upgrades.
	WS http.Handler

	Version string
	Started time.Time
}

// ArenaHandle is the slice of the live arena the API needs. An interface rather
// than the concrete type so the API package does not depend on the arena's
// internals — and so it compiles and serves backtests before the arena exists.
type ArenaHandle interface {
	Snapshot() any
	Leaderboard() []model.LeaderboardRow
	SessionID() string
	Running() bool
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/instruments", s.listInstruments)
	mux.HandleFunc("GET /api/agents", s.listAgents)
	mux.HandleFunc("POST /api/agents", s.createAgent)
	mux.HandleFunc("GET /api/agents/{id}", s.getAgent)

	mux.HandleFunc("POST /api/backtests", s.createBacktest)
	mux.HandleFunc("GET /api/backtests", s.listBacktests)
	mux.HandleFunc("GET /api/backtests/{id}", s.getBacktest)
	mux.HandleFunc("GET /api/backtests/{id}/result", s.getBacktestResult)

	mux.HandleFunc("GET /api/arena", s.arenaSnapshot)
	mux.HandleFunc("GET /api/arena/leaderboard", s.arenaLeaderboard)
	mux.HandleFunc("GET /api/arena/reasoning", s.arenaReasoning)
	mux.HandleFunc("GET /api/arena/fills", s.arenaFills)
	mux.HandleFunc("GET /api/sessions/{id}/equity", s.sessionEquity)

	if s.WS != nil {
		mux.Handle("/ws", s.WS)
	}

	return s.withMiddleware(mux)
}

// --- middleware ------------------------------------------------------------

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return s.recoverPanics(s.cors(s.logRequests(next)))
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		// WebSocket upgrades stay open for the life of the connection; logging
		// their duration as a request latency would be noise.
		if rec.status == http.StatusSwitchingProtocols {
			return
		}
		s.Log.Debug("http",
			"method", r.Method, "path", r.URL.Path,
			"status", rec.status, "ms", time.Since(started).Milliseconds())
	})
}

// recoverPanics keeps one bad request from taking down the server. A panicking
// handler in a live arena would also stop the market feed, which is a much
// larger blast radius than the request that caused it.
func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.Log.Error("panic in handler", "path", r.URL.Path, "panic", rec)
				writeError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	allowed := map[string]bool{}
	wildcard := false
	for _, o := range s.CORSOrigins {
		if o == "*" {
			wildcard = true
		}
		allowed[o] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		// Echo the specific origin rather than "*" so credentialed requests
		// remain possible and the allowlist stays meaningful.
		if origin != "" && (wildcard || allowed[origin]) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// statusRecorder wraps a ResponseWriter to capture the status code.
//
// The delegating Hijack is not optional. A WebSocket upgrade takes the raw
// connection over from net/http, which it can only do if the ResponseWriter it
// is handed implements http.Hijacker — and a wrapper that does not implement it
// silently hides the capability of the writer underneath. The failure mode is
// a bare HTTP 500 on every upgrade with nothing in the logs to say why, which
// is exactly what happened: the dashboard loaded, showed data from REST, and
// sat at "reconnecting" forever.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("the underlying ResponseWriter cannot be hijacked")
	}
	r.status = http.StatusSwitchingProtocols
	return hijacker.Hijack()
}

// Flush keeps streaming responses working through the wrapper for the same
// reason: a wrapper that drops an interface takes the behaviour with it.
func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// --- handlers --------------------------------------------------------------

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	live := ""
	if s.Arena != nil && s.Arena.Running() {
		live = s.Arena.SessionID()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"version":       s.Version,
		"uptime_s":      int(time.Since(s.Started).Seconds()),
		"agent_service": s.AgentURL,
		"live_session":  live,
	})
}

func (s *Server) listInstruments(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Catalog.List())
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := s.Store.ListAgents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if agents == nil {
		agents = []model.Agent{}
	}
	writeJSON(w, http.StatusOK, agents)
}

func (s *Server) getAgent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "agent id must be a number")
		return
	}
	a, err := s.Store.GetAgent(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such agent")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a)
}

type createAgentRequest struct {
	Name       string          `json:"name"`
	Strategy   string          `json:"strategy"`
	Kind       string          `json:"kind"`
	Config     json.RawMessage `json:"config"`
	WebhookURL string          `json:"webhook_url"`
	OwnerLabel string          `json:"owner_label"`
}

func (s *Server) createAgent(w http.ResponseWriter, r *http.Request) {
	var req createAgentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 40 {
		writeError(w, http.StatusBadRequest, "name is required and must be at most 40 characters")
		return
	}
	kind := model.AgentKind(req.Kind)
	if kind == "" {
		kind = model.KindHosted
	}
	if kind != model.KindHosted && kind != model.KindWebhook {
		writeError(w, http.StatusBadRequest, "kind must be hosted or webhook")
		return
	}
	if kind == model.KindWebhook && !strings.HasPrefix(req.WebhookURL, "https://") {
		writeError(w, http.StatusBadRequest, "a webhook agent needs an https webhook_url")
		return
	}
	if req.Strategy == "" {
		req.Strategy = "momentum"
	}

	key, hash := NewAPIKey()
	agent := &model.Agent{
		Name:         req.Name,
		Kind:         kind,
		Strategy:     req.Strategy,
		Config:       req.Config,
		WebhookURL:   req.WebhookURL,
		OwnerKeyHash: hash,
		OwnerLabel:   req.OwnerLabel,
		Status:       model.StatusActive,
	}
	if err := s.Store.CreateAgent(r.Context(), agent); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeError(w, http.StatusConflict, "an agent with that name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// The key is returned exactly once and never stored in plaintext.
	writeJSON(w, http.StatusCreated, map[string]any{
		"agent":   agent,
		"api_key": key,
		"notice":  "Save this key now. It is not stored and cannot be shown again.",
	})
}

func (s *Server) createBacktest(w http.ResponseWriter, r *http.Request) {
	var req jobs.Request
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}
	sess, err := s.Queue.Submit(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, sess)
}

func (s *Server) listBacktests(w http.ResponseWriter, r *http.Request) {
	limit := intQuery(r, "limit", 25)
	sessions, err := s.Store.ListSessions(r.Context(), model.SessionBacktest, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sessions == nil {
		sessions = []model.Session{}
	}
	writeJSON(w, http.StatusOK, sessions)
}

func (s *Server) getBacktest(w http.ResponseWriter, r *http.Request) {
	sess, err := s.Store.GetSession(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such backtest")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The result blob is large; the status endpoint is polled while a job runs,
	// so it returns everything except that.
	sess.Result = nil
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) getBacktestResult(w http.ResponseWriter, r *http.Request) {
	sess, err := s.Store.GetSession(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such backtest")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(sess.Result) == 0 {
		// 409 rather than 404: the backtest exists, it just is not finished.
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":    "this backtest has no result yet",
			"status":   sess.Status,
			"progress": sess.Progress,
			"message":  sess.Error,
		})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(sess.Result)
}

func (s *Server) arenaSnapshot(w http.ResponseWriter, r *http.Request) {
	if s.Arena == nil || !s.Arena.Running() {
		writeJSON(w, http.StatusOK, map[string]any{"running": false})
		return
	}
	writeJSON(w, http.StatusOK, s.Arena.Snapshot())
}

func (s *Server) arenaLeaderboard(w http.ResponseWriter, r *http.Request) {
	if s.Arena == nil || !s.Arena.Running() {
		writeJSON(w, http.StatusOK, []model.LeaderboardRow{})
		return
	}
	writeJSON(w, http.StatusOK, s.Arena.Leaderboard())
}

func (s *Server) arenaReasoning(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("session")
	if sessionID == "" && s.Arena != nil {
		sessionID = s.Arena.SessionID()
	}
	if sessionID == "" {
		writeJSON(w, http.StatusOK, []model.ReasoningEvent{})
		return
	}
	events, err := s.Store.ListReasoning(r.Context(), sessionID, intQuery(r, "limit", 100))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if events == nil {
		events = []model.ReasoningEvent{}
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) arenaFills(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("session")
	if sessionID == "" && s.Arena != nil {
		sessionID = s.Arena.SessionID()
	}
	if sessionID == "" {
		writeJSON(w, http.StatusOK, []model.Fill{})
		return
	}
	agentID, _ := strconv.ParseInt(r.URL.Query().Get("agent"), 10, 64)
	fills, err := s.Store.ListFills(r.Context(), sessionID, agentID, intQuery(r, "limit", 200))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if fills == nil {
		fills = []model.Fill{}
	}
	writeJSON(w, http.StatusOK, fills)
}

func (s *Server) sessionEquity(w http.ResponseWriter, r *http.Request) {
	agentID, err := strconv.ParseInt(r.URL.Query().Get("agent"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "an agent id is required")
		return
	}
	points, err := s.Store.ListEquity(r.Context(), r.PathValue("id"), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if points == nil {
		points = []model.EquityPoint{}
	}
	writeJSON(w, http.StatusOK, points)
}

// --- helpers ---------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// The status line is already sent, so there is nothing useful to do but
		// stop writing.
		return
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// decodeJSON reads a request body with a size cap and rejects unknown fields.
//
// Rejecting unknown fields turns a typo in a client's JSON into a clear 400
// rather than a silently ignored setting — the kind of bug where someone
// configures `starting_capital` instead of `starting_cash` and spends an hour
// wondering why it had no effect.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return err
	}
	return nil
}

func intQuery(r *http.Request, key string, fallback int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(key)); err == nil && v > 0 {
		return v
	}
	return fallback
}
