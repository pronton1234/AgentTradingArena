package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

type contextKey string

const agentContextKey contextKey = "arena.agent"

// AgentFrom returns the authenticated agent, if the route was authenticated.
func AgentFrom(ctx context.Context) (*model.Agent, bool) {
	agent, ok := ctx.Value(agentContextKey).(*model.Agent)
	return agent, ok
}

// requireAgent authenticates a request by its owner's API key.
//
// The key is sent as `Authorization: Bearer ata_…` and matched by hash — the
// plaintext key exists only in the response to the registration call and in
// whatever the owner saved it into. A hash lookup means a database dump does
// not hand over anyone's credentials.
func (s *Server) requireAgent(next func(http.ResponseWriter, *http.Request, *model.Agent)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := bearerToken(r)
		if key == "" {
			writeError(w, http.StatusUnauthorized, "an API key is required: Authorization: Bearer ata_…")
			return
		}
		agent, err := s.Store.AgentByKeyHash(r.Context(), HashAPIKey(key))
		if errors.Is(err, store.ErrNotFound) {
			// Deliberately identical to a missing key: distinguishing "no key"
			// from "wrong key" tells an attacker when they have found a real one.
			writeError(w, http.StatusUnauthorized, "that API key is not recognised")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if agent.Status == model.StatusDisqualified {
			writeError(w, http.StatusForbidden, "this agent has been disqualified")
			return
		}
		if !s.Limiter.Allow(agent.OwnerKeyHash) {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "rate limit exceeded for this API key")
			return
		}

		ctx := context.WithValue(r.Context(), agentContextKey, agent)
		next(w, r.WithContext(ctx), agent)
	}
}

func bearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	if header == "" {
		return ""
	}
	const prefix = "Bearer "
	if len(header) > len(prefix) && strings.EqualFold(header[:len(prefix)], prefix) {
		return strings.TrimSpace(header[len(prefix):])
	}
	return ""
}

// RateLimiter is a fixed-window counter per key.
//
// A token bucket would be smoother, but this API's limits exist to stop one
// misbehaving client from monopolising the platform, not to shape traffic
// precisely — and a counter that anyone can read in ten seconds is worth more
// here than a marginally better burst profile.
type RateLimiter struct {
	limit  int
	window time.Duration

	mu      sync.Mutex
	windows map[string]*window
}

type window struct {
	count int
	start time.Time
}

func NewRateLimiter(limit int, per time.Duration) *RateLimiter {
	return &RateLimiter{limit: limit, window: per, windows: map[string]*window{}}
}

func (l *RateLimiter) Allow(key string) bool {
	if l == nil || l.limit <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	w, ok := l.windows[key]
	if !ok || now.Sub(w.start) >= l.window {
		l.windows[key] = &window{count: 1, start: now}
		// Opportunistic sweep: without it, one request per key would leak an
		// entry per key forever.
		if len(l.windows) > 4096 {
			for k, v := range l.windows {
				if now.Sub(v.start) >= l.window {
					delete(l.windows, k)
				}
			}
		}
		return true
	}
	if w.count >= l.limit {
		return false
	}
	w.count++
	return true
}
