package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/pronton1234/agent-trading-arena/platform/internal/duel"
	"github.com/pronton1234/agent-trading-arena/platform/internal/elo"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

func (s *Server) registerDuelRoutes(mux *http.ServeMux) {
	// The ladder is public. It is the most interesting page on the site and
	// requiring an account to look at it would be a strange choice.
	mux.HandleFunc("GET /api/ladder/{market}", s.ladder)
	mux.HandleFunc("GET /api/duels", s.listDuels)
	mux.HandleFunc("GET /api/duels/{id}", s.getDuel)
	mux.HandleFunc("GET /api/duels/{id}/replay", s.duelReplay)

	// Starting one needs an account, because it spends compute and moves a
	// rating that belongs to somebody.
	mux.HandleFunc("POST /api/duels", s.startDuel)
}

func (s *Server) ladder(w http.ResponseWriter, r *http.Request) {
	market := elo.Market(r.PathValue("market"))
	if !elo.ValidMarket(market) {
		writeError(w, http.StatusNotFound, "there is no ladder for that market")
		return
	}
	rows, err := s.Store.Leaderboard(r.Context(), market, intQuery(r, "limit", 100))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows == nil {
		rows = []model.LadderEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"market": market, "entries": rows})
}

func (s *Server) listDuels(w http.ResponseWriter, r *http.Request) {
	var agentID int64
	if raw := r.URL.Query().Get("agent_id"); raw != "" {
		agentID, _ = strconv.ParseInt(raw, 10, 64)
	}
	duels, err := s.Store.ListDuels(r.Context(), agentID, intQuery(r, "limit", 50))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if duels == nil {
		duels = []model.Duel{}
	}
	writeJSON(w, http.StatusOK, duels)
}

func (s *Server) getDuel(w http.ResponseWriter, r *http.Request) {
	d, err := s.Store.GetDuel(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNoDuel) {
		writeError(w, http.StatusNotFound, "no such duel")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// duelReplay returns the whole recording: both equity curves, every fill and
// every line of reasoning, which is what the browser animates.
//
// Sent whole rather than streamed. It is a recording of something that already
// happened, so there is nothing to wait for, and having it all client-side is
// what lets the scrubber move backwards as cheaply as forwards.
func (s *Server) duelReplay(w http.ResponseWriter, r *http.Request) {
	raw, err := s.Store.DuelReplay(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNoDuel) {
		writeError(w, http.StatusNotFound, "that duel has no replay")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	// A finished duel never changes, so it can be cached hard.
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	w.Write(raw)
}

type challengeRequest struct {
	ChallengerID int64  `json:"challenger_id"`
	OpponentID   int64  `json:"opponent_id"`
	Market       string `json:"market"`
	Interference bool   `json:"interference"`
	// Which pool the twenty-five names are drawn from: tech, energy, finance,
	// healthcare, crypto. Empty means the whole market for the class.
	Sector string `json:"sector,omitempty"`
	// Leave the opponent out and set this to be paired by rating.
	AutoPair bool `json:"auto_pair"`
}

func (s *Server) startDuel(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if s.Duels == nil {
		writeError(w, http.StatusNotImplemented, "duels are not enabled on this deployment")
		return
	}
	// Duels are rated and cost compute on both sides, so they follow the plan
	// that includes building the agent in the first place. Watching one, and
	// reading the ladder, stay free.
	if s.Billing != nil {
		if refusal := s.Billing.CheckDuel(user); refusal != nil {
			s.refuse(w, refusal)
			return
		}
	}

	var body challengeRequest
	if decodeJSON(w, r, &body) != nil {
		return
	}

	// The challenger must be the caller's own agent. Otherwise anyone could
	// send someone else's agent into a duel and move their rating.
	agent, err := s.Store.GetAgent(r.Context(), body.ChallengerID)
	if err != nil || agent == nil || agent.OwnerUserID != user.ID {
		writeError(w, http.StatusNotFound, "no such agent")
		return
	}

	market := elo.Market(body.Market)
	if !elo.ValidMarket(market) {
		writeError(w, http.StatusBadRequest, "duels are only rated for crypto and equities")
		return
	}

	opponentID := body.OpponentID
	if body.AutoPair || opponentID == 0 {
		opponentID, err = s.Duels.AutoPair(r.Context(), body.ChallengerID, market)
		if errors.Is(err, duel.ErrNoOpponent) {
			writeError(w, http.StatusConflict,
				"nobody close enough in rating is available right now")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	// A duel is computed synchronously: 250 daily bars against warm sandboxes
	// is seconds, and waiting for a result beats polling for one.
	ctx, cancel := contextWithTimeout(r, duel.Timeout)
	defer cancel()

	result, err := s.Duels.Fight(ctx, duel.Request{
		ChallengerID: body.ChallengerID,
		OpponentID:   opponentID,
		Market:       market,
		Interference: body.Interference,
		Sector:       strings.ToLower(strings.TrimSpace(body.Sector)),
	})
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, duel.ErrSameAgent), errors.Is(err, duel.ErrUnknownMarket):
			status = http.StatusBadRequest
		case errors.Is(err, duel.ErrUnknownAgent):
			status = http.StatusNotFound
		case errors.Is(err, duel.ErrNotRunnable):
			status = http.StatusPreconditionFailed
		}
		writeError(w, status, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, result)
}

// SeedExampleRatings pegs the reference agents.
//
// The three example agents sit at fixed ratings so the ladder has stable
// rungs: a newcomer who beats the momentum agent has learned something
// specific, and that meaning would drift if the yardstick moved.
func (s *Server) SeedExampleRatings(ctx context.Context, ratings map[string]float64) error {
	for name, value := range ratings {
		agent, err := s.Store.GetAgentByName(ctx, name)
		if err != nil || agent == nil {
			continue // not every deployment registers every example
		}
		for _, market := range elo.Markets() {
			existing, err := s.Store.Rating(ctx, agent.ID, market)
			if err != nil {
				return err
			}
			existing.AgentID = agent.ID
			existing.Market = market
			existing.Rating = value
			existing.Fixed = true
			if err := s.Store.PutRating(ctx, existing); err != nil {
				return err
			}
		}
	}
	return nil
}
