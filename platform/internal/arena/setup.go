package arena

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/agents"
	"github.com/pronton1234/agent-trading-arena/platform/internal/calendar"
	"github.com/pronton1234/agent-trading-arena/platform/internal/liveengine"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
	"github.com/pronton1234/agent-trading-arena/platform/internal/ws"
)

// ReferenceAgent describes one of the agents the arena seeds itself with.
type ReferenceAgent struct {
	Name     string
	Strategy string
	// Model diversity is deliberate: identical models herd, and correlated
	// agents look like a consensus when they are one opinion counted twice.
	Model string
}

// DefaultReferenceAgents is the roster the arena starts with.
func DefaultReferenceAgents() []ReferenceAgent {
	return []ReferenceAgent{
		{Name: "momentum-opus", Strategy: "momentum", Model: "claude-opus-5"},
		{Name: "contrarian-sonnet", Strategy: "contrarian", Model: "claude-sonnet-5"},
		{Name: "maker-haiku", Strategy: "market_maker", Model: "claude-haiku-4-5-20251001"},
	}
}

// SetupConfig is everything Build needs to assemble a live session.
type SetupConfig struct {
	SessionID      string
	EnginePath     string
	AgentURL       string
	AgentTimeout   time.Duration
	TickInterval   time.Duration
	StartingCash   float64
	LLMEveryNTicks int
	// How long a third-party webhook agent has to answer before it forfeits
	// its turn.
	WebhookTimeout time.Duration

	CryptoSymbols []string
	EquitySymbols []string
	CoinbaseWS    string
	EquityBaseURL string

	// Kalshi is optional; without credentials the arena runs crypto and
	// equities and says so.
	KalshiBaseURL  string
	KalshiKeyID    string
	KalshiKeyPath  string
	KalshiMarkets  int

	Logger *slog.Logger
}

// Build assembles a live arena: engine, feeds, instruments and competitors.
func Build(
	ctx context.Context,
	cfg SetupConfig,
	st store.Store,
	hub *ws.Hub,
	catalog *marketdata.Catalog,
	log *slog.Logger,
) (*Arena, error) {
	engine := liveengine.New(cfg.EnginePath, log)
	a := New(engine, st, hub, calendar.NewRegistry(), catalog, Options{
		SessionID:      cfg.SessionID,
		TickInterval:   cfg.TickInterval,
		StartingCash:   cfg.StartingCash,
		LLMEveryNTicks: cfg.LLMEveryNTicks,
		WebhookTimeout: cfg.WebhookTimeout,
		Logger:         log,
	})

	// --- crypto ------------------------------------------------------------
	if len(cfg.CryptoSymbols) > 0 {
		for _, symbol := range cfg.CryptoSymbols {
			inst, ok := catalog.Get(symbol)
			if !ok {
				return nil, fmt.Errorf("unknown crypto symbol %q", symbol)
			}
			a.AddInstrument(inst)
		}
		a.AddFeed(marketdata.NewCoinbase(cfg.CoinbaseWS, cfg.CryptoSymbols, log))
	}

	// --- equities ----------------------------------------------------------
	if len(cfg.EquitySymbols) > 0 {
		for _, symbol := range cfg.EquitySymbols {
			inst, ok := catalog.Get(symbol)
			if !ok {
				return nil, fmt.Errorf("unknown equity symbol %q", symbol)
			}
			a.AddInstrument(inst)
		}
		a.AddFeed(marketdata.NewEquities(cfg.EquityBaseURL, cfg.EquitySymbols, log))
	}

	// --- event contracts ---------------------------------------------------
	if cfg.KalshiKeyID != "" && cfg.KalshiKeyPath != "" {
		key, err := marketdata.LoadPrivateKey(cfg.KalshiKeyPath)
		if err != nil {
			// Not fatal. A missing or unreadable key means no prediction
			// markets this session, not no session.
			log.Warn("Kalshi disabled", "err", err)
		} else {
			k := marketdata.NewKalshi(cfg.KalshiBaseURL, cfg.KalshiKeyID, key, log)
			if cfg.KalshiMarkets > 0 {
				k.MaxMarkets = cfg.KalshiMarkets
			}
			if err := k.Discover(ctx); err != nil {
				log.Warn("Kalshi market discovery failed; continuing without it", "err", err)
			} else {
				for _, inst := range k.Instruments() {
					catalog.Add(inst)
					a.AddInstrument(inst)
					if err := st.UpsertInstrument(ctx, inst); err != nil {
						log.Debug("could not persist a Kalshi instrument", "err", err)
					}
				}
				a.AddFeed(k)
			}
		}
	}

	if len(a.instruments) == 0 {
		return nil, fmt.Errorf("no instruments available for the arena")
	}

	// --- competitors -------------------------------------------------------
	client := agents.NewHosted(cfg.AgentURL, cfg.AgentTimeout, log)
	if err := client.Health(ctx); err != nil {
		return nil, fmt.Errorf("agent service is not ready: %w", err)
	}
	a.SetHostedClient(client)

	for i, ref := range DefaultReferenceAgents() {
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
				return nil, fmt.Errorf("creating %s: %w", ref.Name, err)
			}
		} else if err != nil {
			return nil, err
		} else {
			// A previously halted reference agent starts each session fresh.
			if agent.Status != model.StatusActive {
				_ = st.UpdateAgentStatus(ctx, agent.ID, model.StatusActive)
				agent.Status = model.StatusActive
			}
		}

		a.AddCompetitor(&Competitor{
			ID:       agent.ID,
			EngineID: uint32(i + 1),
			Name:     agent.Name,
			Strategy: agent.Strategy,
			Config:   agent.Config,
			Client:   client,
		})
	}

	return a, nil
}
