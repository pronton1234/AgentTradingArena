package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/billing"
	"github.com/pronton1234/agent-trading-arena/platform/internal/liverun"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

func (s *Server) registerLiveRunRoutes(mux *http.ServeMux) {
	// The public listing is mounted regardless: watching is free, and a
	// deployment that cannot start runs can still show the ones it has.
	mux.HandleFunc("GET /api/live-runs/public", s.publicLiveRuns)
	if s.LiveRuns == nil {
		return
	}
	mux.HandleFunc("GET /api/live-runs", s.myLiveRuns)
	mux.HandleFunc("POST /api/live-runs", s.startLiveRun)
	mux.HandleFunc("GET /api/live-runs/{id}", s.getLiveRun)
	mux.HandleFunc("POST /api/live-runs/{id}/stop", s.stopLiveRun)
	mux.HandleFunc("POST /api/live-runs/{id}/visibility", s.setLiveRunVisibility)
}

type startLiveRequest struct {
	AgentID      int64    `json:"agent_id"`
	Symbols      []string `json:"symbols"`
	StartingCash float64  `json:"starting_cash"`
	// How often it decides, in seconds.
	TickSeconds int  `json:"tick_seconds"`
	Public      bool `json:"public"`
}

func (s *Server) startLiveRun(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body startLiveRequest
	if decodeJSON(w, r, &body) != nil {
		return
	}

	// The plan gate comes before any work: starting an engine and then
	// refusing would leave a process behind for a run nobody is allowed.
	if s.Billing != nil {
		usage, err := s.Billing.UsageFor(r.Context(), user)
		if err == nil {
			if running, err := s.Store.CountRunningLiveRunsForUser(r.Context(), user.ID); err == nil {
				usage.LiveAgents = running
			}
			if refusal := billing.AllowLive(s.Billing.TierFor(user), usage); refusal != nil && s.Billing.Enabled() {
				s.refuse(w, refusal)
				return
			}
		}
	}

	agent, err := s.Store.GetAgent(r.Context(), body.AgentID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such agent")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if agent.OwnerUserID != user.ID {
		// Not 403: saying "that is not yours" confirms it exists.
		writeError(w, http.StatusNotFound, "no such agent")
		return
	}
	if agent.Kind != model.KindAuthored {
		writeError(w, http.StatusBadRequest,
			"only agents you wrote here can be run live; a webhook agent competes in duels and the arena")
		return
	}

	cash, err := billing.CheckCapital(body.StartingCash)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	version, err := s.Store.CurrentAgentVersion(r.Context(), agent.ID)
	if err != nil || version == nil {
		writeError(w, http.StatusBadRequest, "that agent has no saved version to run")
		return
	}

	run, err := s.LiveRuns.Start(r.Context(), user, agent, version.Code, liverun.Request{
		Symbols:      body.Symbols,
		StartingCash: cash,
		Tick:         time.Duration(body.TickSeconds) * time.Second,
		Public:       body.Public,
	})
	if err != nil {
		s.Log.Info("could not start a live run", "user", user.ID, "err", err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Log.Info("live run started",
		"run", run.ID, "agent", agent.Name, "symbols", run.Symbols, "tick", run.TickSeconds)
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) myLiveRuns(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	runs, err := s.Store.ListLiveRunsForUser(r.Context(), user.ID, intQuery(r, "limit", 25))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runs":  runs,
		"limit": s.liveAllowance(r, user),
	})
}

// liveAllowance is how many live agents this account may have at once, so the
// page can say "2 of 3" rather than discovering the limit by hitting it.
func (s *Server) liveAllowance(r *http.Request, user *model.User) int {
	if s.Billing == nil || !s.Billing.Enabled() {
		return liverun.MaxSymbols // billing off: not the constraint that matters
	}
	return billing.PlanFor(s.Billing.TierFor(user)).LiveAgents
}

func (s *Server) getLiveRun(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	run, err := s.Store.GetLiveRun(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (run != nil && run.OwnerUserID != user.ID && !run.Public) {
		writeError(w, http.StatusNotFound, "no such live run")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The equity curve and the reasoning are what somebody actually came to
	// look at. Both are already persisted against the session id, which for a
	// live run is the run id — so this is a read, not new bookkeeping.
	equity, err := s.Store.ListEquity(r.Context(), run.ID, run.AgentID)
	if err != nil {
		s.Log.Info("could not read live run equity", "run", run.ID, "err", err)
	}
	if equity == nil {
		equity = []model.EquityPoint{}
	}
	reasoning, err := s.Store.ListReasoning(r.Context(), run.ID, intQuery(r, "reasoning", 40))
	if err != nil {
		s.Log.Info("could not read live run reasoning", "run", run.ID, "err", err)
	}
	if reasoning == nil {
		reasoning = []model.ReasoningEvent{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"run": run,
		// Nil when the run is not live on this machine — finished, or started
		// before a restart.
		"state":     s.LiveRuns.Snapshot(run.ID),
		"live":      s.LiveRuns.Running(run.ID),
		"equity":    equity,
		"reasoning": reasoning,
	})
}

func (s *Server) stopLiveRun(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	run, err := s.Store.GetLiveRun(r.Context(), r.PathValue("id"))
	if err != nil || run.OwnerUserID != user.ID {
		writeError(w, http.StatusNotFound, "no such live run")
		return
	}
	if err := s.LiveRuns.Stop(r.Context(), run.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stopped": true})
}

func (s *Server) setLiveRunVisibility(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Public bool `json:"public"`
	}
	if decodeJSON(w, r, &body) != nil {
		return
	}
	run, err := s.Store.GetLiveRun(r.Context(), r.PathValue("id"))
	if err != nil || run.OwnerUserID != user.ID {
		writeError(w, http.StatusNotFound, "no such live run")
		return
	}
	if err := s.Store.SetLiveRunPublic(r.Context(), run.ID, body.Public); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"public": body.Public})
}

func (s *Server) publicLiveRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.Store.ListPublicLiveRuns(r.Context(), intQuery(r, "limit", 25))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// mayReadSession reports whether the caller can see a session's contents.
//
// Almost every session is public — a backtest anybody can open, the arena
// everybody watches. The exception is a live run somebody chose to keep to
// themselves, and this is the one place that distinction has to be enforced,
// because a live run's session id *is* its run id.
func (s *Server) mayReadSession(r *http.Request, sessionID string) bool {
	run, err := s.Store.GetLiveRun(r.Context(), sessionID)
	if err != nil {
		// Not a live run at all: an ordinary session, readable as before.
		return true
	}
	if run.Public {
		return true
	}
	if s.Auth == nil {
		return false
	}
	user, ok := s.Auth.UserFromRequest(r)
	return ok && user.ID == run.OwnerUserID
}
