package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

// privacyStore answers only what mayReadSession asks.
type privacyStore struct {
	store.Store
	runs map[string]*model.LiveRun
}

func (p *privacyStore) GetLiveRun(_ context.Context, id string) (*model.LiveRun, error) {
	if r, ok := p.runs[id]; ok {
		return r, nil
	}
	return nil, store.ErrNotFound
}

// A live run's session id *is* its run id, so the generic session endpoints
// reach it. Without a check, anybody holding the id could read a private
// agent's equity curve — and "the id is not in a public listing" is not access
// control.
func TestAPrivateRunIsNotReadableThroughTheSessionEndpoint(t *testing.T) {
	st := &privacyStore{runs: map[string]*model.LiveRun{
		"live-private": {ID: "live-private", OwnerUserID: 7, Public: false, ExpiresAt: time.Now()},
		"live-public":  {ID: "live-public", OwnerUserID: 7, Public: true, ExpiresAt: time.Now()},
	}}
	// No Auth service: nobody can prove they are the owner.
	s := &Server{Store: st}

	r := httptest.NewRequest(http.MethodGet, "/api/sessions/live-private/equity", nil)
	if s.mayReadSession(r, "live-private") {
		t.Error("a private live run was readable by an anonymous caller")
	}

	r = httptest.NewRequest(http.MethodGet, "/api/sessions/live-public/equity", nil)
	if !s.mayReadSession(r, "live-public") {
		t.Error("a run its owner made public was refused")
	}
}

// Every other session stays open. Backtests and the arena are meant to be read.
func TestOrdinarySessionsAreStillReadable(t *testing.T) {
	st := &privacyStore{runs: map[string]*model.LiveRun{}}
	s := &Server{Store: st}

	r := httptest.NewRequest(http.MethodGet, "/api/sessions/bt-123/equity", nil)
	if !s.mayReadSession(r, "bt-123") {
		t.Error("an ordinary backtest session was refused")
	}
}
