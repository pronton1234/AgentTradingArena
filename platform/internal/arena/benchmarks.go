package arena

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pronton1234/agent-trading-arena/platform/internal/elo"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

// BenchmarkRating is where each reference agent is pegged on the ladder.
//
// They are rungs, not competitors. A newcomer who beats the market maker has
// learned something specific, and that meaning only holds if the yardstick
// stays still — so these ratings never move, however many duels they lose.
//
// Spaced about 150 points apart so there is a visible progression from a new
// agent's 1200 rather than a single wall to climb.
var BenchmarkRating = map[string]float64{
	"maker-haiku":       1250,
	"contrarian-sonnet": 1400,
	"momentum-opus":     1550,
}

// benchmarkStore is what registering the reference agents needs.
type benchmarkStore interface {
	GetAgentByName(ctx context.Context, name string) (*model.Agent, error)
	CreateAgent(ctx context.Context, a *model.Agent) error
	Rating(ctx context.Context, agentID int64, market elo.Market) (elo.Rating, error)
	PutRating(ctx context.Context, r elo.Rating) error
}

// EnsureBenchmarks registers the reference agents and pegs their ratings.
//
// Called at start-up rather than when the live arena starts, because the ladder
// and the landing page exist whether or not anyone is running a live session,
// and a ladder with no rungs tells a visitor nothing about what a rating means.
func EnsureBenchmarks(ctx context.Context, st benchmarkStore) error {
	for _, ref := range DefaultReferenceAgents() {
		agent, err := st.GetAgentByName(ctx, ref.Name)
		if err == store.ErrNotFound {
			agent = &model.Agent{
				Name:     ref.Name,
				Kind:     model.KindHosted,
				Strategy: ref.Strategy,
				Config:   json.RawMessage(fmt.Sprintf(`{"model":%q}`, ref.Model)),
				Status:   model.StatusActive,
			}
			if err := st.CreateAgent(ctx, agent); err != nil {
				return fmt.Errorf("registering %s: %w", ref.Name, err)
			}
		} else if err != nil {
			return err
		}

		rating, ok := BenchmarkRating[ref.Name]
		if !ok {
			continue
		}
		for _, market := range elo.Markets() {
			existing, err := st.Rating(ctx, agent.ID, market)
			if err != nil {
				return err
			}
			// The record is kept — a benchmark's wins and losses are worth
			// showing — but the number itself is reset every start-up, so a
			// bug that moved it cannot leave the ladder permanently skewed.
			existing.AgentID = agent.ID
			existing.Market = market
			existing.Rating = rating
			existing.Fixed = true
			if err := st.PutRating(ctx, existing); err != nil {
				return err
			}
		}
	}
	return nil
}
