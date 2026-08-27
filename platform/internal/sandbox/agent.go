package sandbox

import (
	"context"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/agents"
)

// Agent adapts a lump of user code to the interface the arena already speaks.
//
// From the arena's point of view this is indistinguishable from a hosted agent
// or a webhook: it is asked for a decision and gets one, or gets a hold. The
// container, the fork server and the resource limits are all on the other side
// of that.
type Agent struct {
	// ID is the platform's agent id, used to resolve whose model key a
	// brokered ask_model() call spends.
	ID   int64
	Name string
	// Code is the version currently registered for this agent. It is passed
	// with every decision rather than uploaded once: a decision is then
	// stateless, any sandbox host can serve it, and rolling back a version
	// takes effect on the next tick with nothing to invalidate.
	Code   string
	Client *Client
	// Budget is how long this agent gets per decision. A duel sets it short.
	Budget time.Duration

	mu sync.Mutex
	// consecutiveFailures counts failures in a row, so a persistently broken
	// agent can be dropped rather than asked 250 more times.
	consecutiveFailures int
}

func (a *Agent) Describe() string { return "sandbox:" + a.Name }

// StrikeLimit is how many failures in a row end an agent's participation.
//
// Three, because one is noise — a timeout under load, a restarted host — and a
// third in a row is a broken agent rather than bad luck. The caller decides
// what to do about it; this only counts.
const StrikeLimit = 3

func (a *Agent) Decide(ctx context.Context, request any) agents.Decision {
	decision := a.Client.Run(ctx, a.ID, a.Code, request, a.Budget)

	a.mu.Lock()
	defer a.mu.Unlock()
	// A hold produced by the platform means the agent failed to decide. A hold
	// the agent chose for itself is a decision, and DecidedBy tells them apart.
	if decision.Reasoning.DecidedBy == "platform" {
		a.consecutiveFailures++
	} else {
		a.consecutiveFailures = 0
	}
	return decision
}

// ConsecutiveFailures reports how many decisions in a row have failed.
func (a *Agent) ConsecutiveFailures() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.consecutiveFailures
}

// Forfeited reports whether this agent has failed often enough in a row to be
// dropped from whatever it is taking part in.
func (a *Agent) Forfeited() bool {
	return a.ConsecutiveFailures() >= StrikeLimit
}

// ResetStrikes clears the count, for a caller starting a fresh contest.
func (a *Agent) ResetStrikes() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.consecutiveFailures = 0
}

var _ agents.Client = (*Agent)(nil)
