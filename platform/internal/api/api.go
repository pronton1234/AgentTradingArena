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
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/auth"
	"github.com/pronton1234/agent-trading-arena/platform/internal/billing"
	"github.com/pronton1234/agent-trading-arena/platform/internal/duel"
	"github.com/pronton1234/agent-trading-arena/platform/internal/jobs"
	"github.com/pronton1234/agent-trading-arena/platform/internal/liverun"
	"github.com/pronton1234/agent-trading-arena/platform/internal/llmbroker"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

type Server struct {
	Store   store.Store
	Queue   *jobs.Queue
	Catalog *marketdata.Catalog
	// Bars for the chart. Nil disables the candles endpoint.
	Candles *marketdata.Candles
	// Finding something to trade, across every venue at once.
	Search   *marketdata.Search
	Log      *slog.Logger
	AgentURL string
	// Origins allowed to call the API from a browser.
	CORSOrigins []string
	// Set by the arena once it is running; nil when no live session exists.
	Arena ArenaHandle
	// Handles WebSocket upgrades.
	WS http.Handler
	// Serves the built dashboard, when one has been built. Nil in development,
	// where Vite serves it.
	Static http.Handler
	// Sign-in. Nil disables the account routes entirely, which is a valid way
	// to run the platform privately.
	Auth *auth.Service
	// Signing in with Google. Safe to leave zero: an unconfigured client
	// reports itself as such and the front end does not offer the button.
	Google *auth.Google
	// Tiers and payments. Nil, or configured without a Stripe key, means every
	// gate is open — a deployment that takes no money is a coherent one.
	Billing *billing.Service
	// Prediction markets, for the endpoint that describes one. Nil where no
	// Kalshi credentials are configured.
	Kalshi *marketdata.Kalshi
	// Live runs: somebody's own agent trading real prices with paper money.
	// Nil where there is no engine or no sandbox to run code in.
	LiveRuns *liverun.Service

	// Model brokering. Nil for a deployment that does not let agents call a
	// model at all, which is a coherent way to run this and the default when no
	// encryption key is configured.
	Broker    *llmbroker.Broker
	SecretBox *llmbroker.SecretBox
	// The ladder. Nil disables duels, which is correct for a deployment
	// without an engine or a sandbox to run them.
	Duels *duel.Service
	// Shared secret the sandbox presents on the internal broker route. Empty
	// closes that route, which is the safe default for an endpoint that spends
	// users' money.
	SandboxToken string
	// Where cached bars live, for the history callback.
	DataDir string

	// Per-key request limiter for authenticated routes.
	Limiter *RateLimiter

	// Where the repository is, so the contract fixtures can be served. The
	// docs page and the "test my webhook" button both read the same files
	// every language validates against, rather than a copy that could drift.
	RepoRoot string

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

	s.registerAuthRoutes(mux)
	s.registerBillingRoutes(mux)
	s.registerLiveRunRoutes(mux)
	s.registerHistoryRoutes(mux)
	s.registerAuthoringRoutes(mux)
	s.registerLLMRoutes(mux)
	s.registerDuelRoutes(mux)
	s.registerWebhookTestRoutes(mux)
	s.registerWebhookProxyRoutes(mux)
	s.registerCandleRoutes(mux)

	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/instruments", s.listInstruments)
	mux.HandleFunc("GET /api/agents", s.listAgents)
	mux.HandleFunc("POST /api/agents", s.createAgent)
	mux.HandleFunc("GET /api/agents/{id}", s.getAgent)
	mux.HandleFunc("GET /api/agents/{id}/performance", s.agentPerformance)
	// Authenticated: only the owner, identified by their API key, may change
	// or withdraw their own agent.
	mux.HandleFunc("POST /api/agents/me/config", s.requireAgent(s.updateOwnAgent))
	mux.HandleFunc("POST /api/agents/me/withdraw", s.requireAgent(s.withdrawOwnAgent))
	mux.HandleFunc("GET /api/agents/me", s.requireAgent(s.getOwnAgent))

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

	// The dashboard is mounted last, on the root pattern, so every route above
	// still wins. Go's mux prefers the more specific pattern regardless, but
	// ordering it this way makes the intent legible.
	if s.Static != nil {
		mux.Handle("/", s.Static)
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

// createAgentRequest is the bring-your-own-agent submission.
//
// Two models, in the order the brief prescribes. A *hosted* agent runs inside
// our own LangGraph harness with the submitter's personality prompt and model
// choice — no sandboxing needed, because no submitted code executes. A
// *webhook* agent runs on the submitter's own machine and is sent market state
// over HTTPS; that is more flexible and strictly riskier, so it is gated on the
// same registration flow plus a signed payload and a hard timeout.
type createAgentRequest struct {
	Name     string `json:"name"`
	Strategy string `json:"strategy"`
	Kind     string `json:"kind"`
	// For hosted agents: personality prompt, model, thresholds.
	Config     json.RawMessage `json:"config"`
	WebhookURL string          `json:"webhook_url"`
	OwnerLabel string          `json:"owner_label"`
}

// The strategies a hosted agent may run. A submitter chooses a graph shape and
// supplies a personality; they do not supply a graph.
var hostedStrategies = map[string]bool{
	"momentum": true, "contrarian": true, "market_maker": true, "event_binary": true,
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
	if kind == model.KindWebhook {
		if err := validateWebhookURL(req.WebhookURL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.Strategy == "" {
		req.Strategy = "momentum"
	}
	if kind == model.KindHosted && !hostedStrategies[req.Strategy] {
		writeError(w, http.StatusBadRequest,
			"strategy must be one of momentum, contrarian, market_maker, event_binary")
		return
	}
	if len(req.Config) > 8<<10 {
		writeError(w, http.StatusBadRequest, "config must be under 8KB")
		return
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
	// Attach the account when one is signed in, so the agent shows up under
	// "my agents". Registering with no account still works — that is the path
	// a webhook owner scripting against the API takes.
	if s.Auth != nil {
		if user, ok := s.Auth.UserFromRequest(r); ok {
			agent.OwnerUserID = user.ID
			if agent.OwnerLabel == "" {
				agent.OwnerLabel = user.Handle
			}
		}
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

	// Who is asking, and whether any of this is their own code. Both are read
	// here rather than taken from the body: a caller who could name either
	// could run on somebody else's allowance.
	var user *model.User
	if s.Auth != nil {
		if u, ok := s.Auth.UserFromRequest(r); ok {
			user = u
			req.OwnerUserID = u.ID
		}
	}
	custom := false
	for _, a := range req.Agents {
		// Either an agent they saved, or code they are still writing. Both are
		// somebody's own work rather than a built-in demonstration, which is
		// the line the free plan draws.
		if a.AgentID != 0 || a.Code != "" {
			custom = true
		}
	}
	if s.Billing != nil {
		if refusal := s.Billing.CheckBacktest(r.Context(), user, custom); refusal != nil {
			s.refuse(w, refusal)
			return
		}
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
	// A live run's session id is the run id, and a private run's equity is its
	// owner's business. Without this, anybody holding the id could read the
	// curve — and "the id is not in a public listing" is not access control.
	if !s.mayReadSession(r, r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "no such session")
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

func (s *Server) getOwnAgent(w http.ResponseWriter, r *http.Request, agent *model.Agent) {
	writeJSON(w, http.StatusOK, agent)
}

type updateConfigRequest struct {
	Config json.RawMessage `json:"config"`
}

// updateOwnAgent lets a submitter retune their agent between sessions.
//
// Config only. Renaming would break the leaderboard's history, and changing the
// strategy would make a name mean two different things across a session — both
// are re-registrations, not edits.
func (s *Server) updateOwnAgent(w http.ResponseWriter, r *http.Request, agent *model.Agent) {
	var req updateConfigRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}
	if len(req.Config) == 0 {
		writeError(w, http.StatusBadRequest, "config is required")
		return
	}
	if len(req.Config) > 8<<10 {
		writeError(w, http.StatusBadRequest, "config must be under 8KB")
		return
	}
	if !json.Valid(req.Config) {
		writeError(w, http.StatusBadRequest, "config is not valid JSON")
		return
	}
	if err := s.Store.UpdateAgentConfig(r.Context(), agent.ID, req.Config); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	agent.Config = req.Config
	writeJSON(w, http.StatusOK, map[string]any{
		"agent":  agent,
		"notice": "Takes effect at the next live session; a running session keeps the config it started with.",
	})
}

func (s *Server) withdrawOwnAgent(w http.ResponseWriter, r *http.Request, agent *model.Agent) {
	if err := s.Store.UpdateAgentStatus(r.Context(), agent.ID, model.StatusDisqualified); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"withdrawn": agent.Name})
}

// agentPerformance is the public per-agent page: standings plus the record.
func (s *Server) agentPerformance(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "agent id must be a number")
		return
	}
	agent, err := s.Store.GetAgent(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such agent")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	sessionID := r.URL.Query().Get("session")
	if sessionID == "" && s.Arena != nil {
		sessionID = s.Arena.SessionID()
	}

	out := map[string]any{"agent": agent}
	if sessionID != "" {
		fills, _ := s.Store.ListFills(r.Context(), sessionID, id, intQuery(r, "limit", 200))
		equity, _ := s.Store.ListEquity(r.Context(), sessionID, id)
		notes, _ := s.Store.ListNotes(r.Context(), sessionID, id, 40)
		out["session_id"] = sessionID
		out["fills"] = orEmpty[model.Fill](fills)
		out["equity_curve"] = orEmpty[model.EquityPoint](equity)
		// The agent's own memory: what it concluded after earlier trades. This
		// is the most legible evidence that agents adapt within a session.
		out["strategy_notes"] = orEmpty[model.StrategyNote](notes)
	}
	if s.Arena != nil {
		for _, row := range s.Arena.Leaderboard() {
			if row.AgentID == id {
				out["standing"] = row
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// orEmpty turns a nil slice into an empty one, so the JSON carries `[]` rather
// than `null` — a browser that assumed a list is a list should not crash.
func orEmpty[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// validateWebhookURL refuses anything that is not a plain public HTTPS endpoint.
//
// A submitted URL is fetched by the server, which makes registration a
// server-side request forgery primitive unless it is constrained: without these
// checks anyone could point an "agent" at an internal address and read the
// response back out of the reasoning feed.
func validateWebhookURL(raw string) error {
	if raw == "" {
		return errors.New("a webhook agent needs a webhook_url")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("webhook_url is not a URL: %w", err)
	}
	if parsed.Scheme != "https" {
		return errors.New("webhook_url must be https")
	}
	host := parsed.Hostname()
	if host == "" {
		return errors.New("webhook_url has no host")
	}
	if isPrivateHost(host) {
		return errors.New("webhook_url must be a public address")
	}
	if parsed.User != nil {
		return errors.New("webhook_url must not contain credentials")
	}
	return nil
}

// isPrivateHost blocks loopback, link-local, private ranges and the cloud
// metadata address. Names are checked too, since `localhost` resolves to
// loopback without ever looking like an IP.
func isPrivateHost(host string) bool {
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") ||
		strings.HasSuffix(lower, ".internal") || strings.HasSuffix(lower, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		// A public-looking name can still resolve into a private range. That is
		// checked again at call time by the webhook client's own dialer;
		// resolving here would only cache an answer that can change.
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return true
	}
	// The cloud metadata endpoint, which is neither loopback nor RFC1918.
	return ip.String() == "169.254.169.254"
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
