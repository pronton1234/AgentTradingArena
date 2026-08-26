package arena

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/agents"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/risk"
)

// admitNewAgents brings agents registered since the session began into the
// running arena.
//
// This is what makes the platform multi-tenant in any meaningful sense: someone
// registers an agent and it appears on the live leaderboard, trading beside the
// reference agents, without restarting anything. Joining late is not a
// disadvantage worth engineering around — every agent starts from the same
// paper capital, and return is measured from its own start.
func (a *Arena) admitNewAgents(ctx context.Context) {
	registered, err := a.store.ListAgents(ctx)
	if err != nil {
		a.log.Debug("could not list agents for admission", "err", err)
		return
	}

	known := make(map[int64]bool, len(a.competitors))
	maxEngineID := uint32(0)
	for _, c := range a.competitors {
		known[c.ID] = true
		if c.EngineID > maxEngineID {
			maxEngineID = c.EngineID
		}
	}

	for _, agent := range registered {
		if known[agent.ID] || agent.Status != model.StatusActive {
			continue
		}
		if len(a.competitors) >= maxCompetitors {
			a.log.Warn("arena is full; not admitting more agents", "limit", maxCompetitors)
			return
		}

		client, err := a.clientFor(agent)
		if err != nil {
			a.log.Warn("cannot admit agent", "agent", agent.Name, "err", err)
			continue
		}

		maxEngineID++
		if err := a.engine.RegisterAgent(maxEngineID, a.opts.StartingCash); err != nil {
			a.log.Error("could not register a new agent with the engine", "agent", agent.Name, "err", err)
			continue
		}

		symbols := make([]string, 0, len(a.instruments))
		for _, inst := range a.instruments {
			symbols = append(symbols, inst.Symbol)
		}

		competitor := &Competitor{
			ID:         agent.ID,
			EngineID:   maxEngineID,
			Name:       agent.Name,
			Strategy:   agent.Strategy,
			Config:     agent.Config,
			Client:     client,
			Limits:     risk.DefaultLimits(a.opts.StartingCash, symbols),
			peakEquity: a.opts.StartingCash,
		}

		a.mu.Lock()
		a.competitors = append(a.competitors, competitor)
		a.mu.Unlock()

		a.log.Info("agent admitted to the live arena",
			"agent", agent.Name, "kind", agent.Kind, "strategy", agent.Strategy)
		_ = a.store.AppendEvent(ctx, a.opts.SessionID, time.Now().UnixNano(), "agent_admitted",
			mustJSON(map[string]any{"agent": agent.Name, "kind": agent.Kind}))
	}
}

// maxCompetitors caps a session. Every agent adds a decision call per tick and
// a portfolio to the snapshot; unbounded growth would make the tick interval
// the binding constraint rather than a design choice.
const maxCompetitors = 24

func (a *Arena) clientFor(agent model.Agent) (agents.Client, error) {
	switch agent.Kind {
	case model.KindHosted:
		return a.hostedClient, nil
	case model.KindWebhook:
		if agent.WebhookURL == "" {
			return nil, fmt.Errorf("webhook agent %s has no URL", agent.Name)
		}
		// The shared secret is derived from the owner's key hash, so the
		// receiver can verify the call came from us without the platform
		// storing another secret it would then have to protect.
		return agents.NewWebhook(agent.WebhookURL, agent.OwnerKeyHash, a.opts.WebhookTimeout, a.log), nil
	default:
		return nil, fmt.Errorf("unknown agent kind %q", agent.Kind)
	}
}

// strikesBeforeDisqualification is how many consecutive failures a webhook
// agent gets before it is removed from the session.
//
// Three rather than one: a single timeout is a bad minute on someone's home
// server, and disqualifying for that would make the arena hostile to exactly
// the participants it is trying to attract. Three consecutive failures is a
// broken agent.
const strikesBeforeDisqualification = 3

// recordOutcome tracks consecutive failures and disqualifies a dead agent.
func (a *Arena) recordOutcome(ctx context.Context, c *Competitor, failed bool) {
	c.mu.Lock()
	if failed {
		c.strikes++
	} else {
		c.strikes = 0
	}
	strikes := c.strikes
	c.mu.Unlock()

	if strikes < strikesBeforeDisqualification {
		return
	}

	reason := fmt.Sprintf("%d consecutive failed decisions", strikes)
	a.log.Warn("agent disqualified", "agent", c.Name, "reason", reason)
	c.halt(reason)
	if err := a.engine.Halt(c.EngineID); err != nil {
		a.log.Error("could not flatten a disqualified agent", "agent", c.Name, "err", err)
	}
	_ = a.store.UpdateAgentStatus(ctx, c.ID, model.StatusDisqualified)

	event := model.ReasoningEvent{
		SessionID: a.opts.SessionID, AgentID: c.ID, AgentName: c.Name,
		TsNano: time.Now().UnixNano(),
		Thesis: "disqualified", Explanation: reason, DecidedBy: "platform",
		Actions: []string{}, Rejections: []string{reason},
	}
	a.hub.Publish("reasoning", event)
	_ = a.store.AppendReasoning(ctx, []model.ReasoningEvent{event})
}

var _ = json.Marshal
