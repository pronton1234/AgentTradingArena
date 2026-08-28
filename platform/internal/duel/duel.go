// Package duel runs head-to-head matches and settles the ladder.
//
// The engine does the trading. This chooses who fights whom, over which
// market, with which seed, and turns the result into a rating change.
//
// Duels are computed synchronously and replayed in the browser afterwards. A
// year of daily bars is 250 decisions per side, and against warm sandboxes
// that is seconds — fast enough that a challenger waits rather than being
// notified, and the replay is then a recording of something that already
// happened rather than a live stream that can stall.
package duel

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/elo"
	"github.com/pronton1234/agent-trading-arena/platform/internal/engineproc"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// WindowBars is how long a duel lasts: a year of daily bars.
//
// Every bar is a decision from both sides, and the result is watched as a
// replay. Longer would be more evidence and a worse experience.
const WindowBars = 250

// WarmupBars precede the window so indicators are warm before either side
// acts. Starting both on a cold moving average would make the first twenty
// decisions noise for both of them.
const WarmupBars = 40

// Timeout bounds one duel end to end.
const Timeout = 10 * time.Minute

var (
	ErrUnknownAgent  = errors.New("no such agent")
	ErrSameAgent     = errors.New("an agent cannot duel itself")
	ErrUnknownMarket = errors.New("duels are only rated for crypto and equities")
	ErrNoOpponent    = errors.New("no opponent close enough in rating is available")
	ErrNotRunnable   = errors.New("that agent has no code to run")
)

// Store is what this package needs from storage.
type Store interface {
	GetAgent(ctx context.Context, id int64) (*model.Agent, error)
	CurrentAgentVersion(ctx context.Context, agentID int64) (*model.AgentVersion, error)

	Rating(ctx context.Context, agentID int64, market elo.Market) (elo.Rating, error)
	PutRating(ctx context.Context, r elo.Rating) error
	RatedOpponents(ctx context.Context, market elo.Market, exclude int64, rating float64) ([]model.LadderEntry, error)

	CreateDuel(ctx context.Context, d *model.Duel) error
	FinishDuel(ctx context.Context, id string, outcome model.DuelOutcome, result json.RawMessage) error
	FailDuel(ctx context.Context, id, reason string) error
}

// Service fights duels.
type Service struct {
	Store  Store
	Engine *engineproc.Runner
	Log    *slog.Logger

	// Where the historical CSVs live.
	DataDir string
	// The Python agent service, for built-in strategies.
	AgentURL string
	// Where the engine can reach this platform, for the webhook signing proxy.
	// Empty means webhook agents cannot duel, which is better than sending
	// them unsigned requests they are right to refuse.
	SelfURL string
	// The sandbox, for authored agents. Empty means authored agents cannot
	// duel, which is the right behaviour for a deployment with nowhere safe to
	// run them.
	SandboxURL string

	// One duel at a time per challenger, so a bored user cannot start twenty
	// and occupy every sandbox worker.
	mu      sync.Mutex
	running map[int64]bool
}

func New(st Store, engine *engineproc.Runner, log *slog.Logger) *Service {
	return &Service{Store: st, Engine: engine, Log: log, running: map[int64]bool{}}
}

// Request is a challenge.
type Request struct {
	ChallengerID int64      `json:"challenger_id"`
	OpponentID   int64      `json:"opponent_id"`
	Market       elo.Market `json:"market"`
	// Whether the two share an order book. The challenger's choice: a market
	// maker wants it on, and something that telegraphs its intentions does not.
	Interference bool `json:"interference"`
	// Sector narrows the pool the duel's universe is drawn from: tech, energy,
	// finance, healthcare, crypto. Empty means the whole market for the class.
	Sector string `json:"sector,omitempty"`
	// Zero means pick one, which is the normal case. A caller may supply one
	// to reproduce a previous duel exactly.
	Seed int64 `json:"seed"`
}

// Result is what a finished duel reports back.
type Result struct {
	Duel    model.Duel      `json:"duel"`
	Replay  json.RawMessage `json:"-"`
	Updates []elo.Update    `json:"rating_updates"`
}

// Fight runs one duel to completion and settles both ratings.
func (s *Service) Fight(ctx context.Context, req Request) (*Result, error) {
	if req.ChallengerID == req.OpponentID {
		return nil, ErrSameAgent
	}
	if !elo.ValidMarket(req.Market) {
		return nil, ErrUnknownMarket
	}

	challenger, err := s.agent(ctx, req.ChallengerID)
	if err != nil {
		return nil, err
	}
	opponent, err := s.agent(ctx, req.OpponentID)
	if err != nil {
		return nil, err
	}

	if !s.claim(req.ChallengerID) {
		return nil, errors.New("that agent is already in a duel")
	}
	defer s.release(req.ChallengerID)

	seed := req.Seed
	if seed == 0 {
		seed = newSeed()
	}

	record := &model.Duel{
		ID:           newDuelID(),
		Market:       string(req.Market),
		Seed:         seed,
		ChallengerID: req.ChallengerID,
		OpponentID:   req.OpponentID,
		Interference: req.Interference,
		Sector:       req.Sector,
		Status:       "running",
		CreatedAt:    time.Now().UTC(),
	}
	if err := s.Store.CreateDuel(ctx, record); err != nil {
		return nil, err
	}

	job, err := s.buildJob(ctx, record, challenger, opponent, req.Market)
	if err != nil {
		_ = s.Store.FailDuel(ctx, record.ID, err.Error())
		return nil, err
	}

	runCtx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()

	raw, err := s.Engine.RunDuel(runCtx, job, func(engineproc.Progress) {})
	if err != nil {
		_ = s.Store.FailDuel(ctx, record.ID, err.Error())
		return nil, fmt.Errorf("the duel could not be run: %w", err)
	}

	var outcome engineOutcome
	if err := json.Unmarshal(raw, &outcome); err != nil {
		_ = s.Store.FailDuel(ctx, record.ID, "the engine returned an unreadable result")
		return nil, fmt.Errorf("decoding the duel result: %w", err)
	}

	record.Status = "done"
	record.Outcome = outcome.Outcome
	record.Margin = outcome.Margin
	record.FromTs = outcome.FromTs
	record.ToTs = outcome.ToTs
	finished := time.Now().UTC()
	record.FinishedAt = &finished

	if err := s.Store.FinishDuel(ctx, record.ID, model.DuelOutcome{
		Outcome: outcome.Outcome,
		Margin:  outcome.Margin,
		FromTs:  outcome.FromTs,
		ToTs:    outcome.ToTs,
	}, raw); err != nil {
		return nil, err
	}

	updates, err := s.settle(ctx, req, score(outcome.Outcome))
	if err != nil {
		// The duel happened and is stored; only the rating failed to move.
		// Report it rather than pretending the whole thing failed.
		s.Log.Error("a duel finished but its rating could not be settled",
			"duel", record.ID, "err", err)
	}

	return &Result{Duel: *record, Replay: raw, Updates: updates}, nil
}

// AutoPair finds an opponent of comparable strength.
func (s *Service) AutoPair(ctx context.Context, challengerID int64, market elo.Market) (int64, error) {
	if !elo.ValidMarket(market) {
		return 0, ErrUnknownMarket
	}
	rating, err := s.Store.Rating(ctx, challengerID, market)
	if err != nil {
		return 0, err
	}
	candidates, err := s.Store.RatedOpponents(ctx, market, challengerID, rating.Rating)
	if err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, ErrNoOpponent
	}
	// Nearest in rating. The query already orders by distance, so the first is
	// the most informative match available.
	return candidates[0].AgentID, nil
}

// --- internals -------------------------------------------------------------

func (s *Service) agent(ctx context.Context, id int64) (*model.Agent, error) {
	a, err := s.Store.GetAgent(ctx, id)
	if err != nil || a == nil {
		return nil, ErrUnknownAgent
	}
	if a.Status != model.StatusActive {
		return nil, fmt.Errorf("%s is not active", a.Name)
	}
	return a, nil
}

func (s *Service) claim(agentID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running[agentID] {
		return false
	}
	s.running[agentID] = true
	return true
}

func (s *Service) release(agentID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, agentID)
}

func (s *Service) settle(ctx context.Context, req Request, challengerScore float64) ([]elo.Update, error) {
	challenger, err := s.Store.Rating(ctx, req.ChallengerID, req.Market)
	if err != nil {
		return nil, err
	}
	opponent, err := s.Store.Rating(ctx, req.OpponentID, req.Market)
	if err != nil {
		return nil, err
	}

	a, b := elo.Apply(challenger, opponent, challengerScore)
	if err := s.Store.PutRating(ctx, challenger.Record(a.After, challengerScore)); err != nil {
		return nil, err
	}
	if err := s.Store.PutRating(ctx, opponent.Record(b.After, 1-challengerScore)); err != nil {
		return nil, err
	}
	return []elo.Update{a, b}, nil
}

// agentSpec describes one side to the engine.
type agentSpec struct {
	AgentID  int64  `json:"agent_id"`
	Name     string `json:"name"`
	Strategy string `json:"strategy"`
	// Where this side is served. Absent means the job's default.
	Endpoint string `json:"endpoint,omitempty"`
	// The code, for an authored agent. The sandbox is stateless: it is sent
	// with every decision rather than uploaded once, so any host can serve it
	// and a rollback takes effect on the next duel.
	Config map[string]any `json:"config,omitempty"`
}

type symbolSpec struct {
	Symbol string `json:"symbol"`
	Path   string `json:"path"`
	Class  string `json:"class"`
}

type engineJob struct {
	DuelID       string       `json:"duel_id"`
	Symbols      []symbolSpec `json:"symbols"`
	Interval     string       `json:"interval"`
	Seed         int64        `json:"seed"`
	WindowBars   int          `json:"window_bars"`
	WarmupBars   int          `json:"warmup_bars"`
	StartingCash float64      `json:"starting_cash"`
	Interference bool         `json:"interference"`
	Challenger   agentSpec    `json:"challenger"`
	Opponent     agentSpec    `json:"opponent"`
	LLMEveryN    int          `json:"llm_every_n"`
	AgentURL     string       `json:"agent_url"`
}

type engineOutcome struct {
	Outcome string  `json:"outcome"`
	Margin  float64 `json:"margin"`
	FromTs  int64   `json:"from_ts"`
	ToTs    int64   `json:"to_ts"`
}

func (s *Service) buildJob(
	ctx context.Context,
	record *model.Duel,
	challenger, opponent *model.Agent,
	market elo.Market,
) (engineJob, error) {
	challengerSpec, err := s.spec(ctx, challenger)
	if err != nil {
		return engineJob{}, err
	}
	opponentSpec, err := s.spec(ctx, opponent)
	if err != nil {
		return engineJob{}, err
	}

	return engineJob{
		DuelID:       record.ID,
		Symbols:      s.symbolsFor(market, record.Sector, record.Seed),
		Interval:     "1d",
		Seed:         record.Seed,
		WindowBars:   WindowBars,
		WarmupBars:   WarmupBars,
		StartingCash: 100_000,
		Interference: record.Interference,
		Challenger:   challengerSpec,
		Opponent:     opponentSpec,
		// No LLM calls inside a duel. 250 decisions per side against a model
		// would make a duel cost real money and take minutes, and the ladder is
		// meant to measure the strategy rather than the budget behind it.
		LLMEveryN: 0,
		AgentURL:  s.AgentURL,
	}, nil
}

func (s *Service) spec(ctx context.Context, a *model.Agent) (agentSpec, error) {
	spec := agentSpec{AgentID: a.ID, Name: a.Name, Strategy: a.Strategy}

	if a.Kind == model.KindWebhook {
		// Not the agent's own URL. The engine posts to {endpoint}/decide with
		// no signature, and a correctly written webhook refuses that — so it
		// goes through the platform, which holds the secret and signs.
		if a.WebhookURL == "" {
			return spec, fmt.Errorf("%w: %s has no webhook URL", ErrNotRunnable, a.Name)
		}
		if s.SelfURL == "" {
			return spec, fmt.Errorf("%w: this deployment cannot reach webhook agents", ErrNotRunnable)
		}
		spec.Endpoint = fmt.Sprintf("%s/internal/webhook/%d",
			strings.TrimRight(s.SelfURL, "/"), a.ID)
		return spec, nil
	}

	if a.Kind != model.KindAuthored {
		// A built-in strategy: the engine's default endpoint serves it.
		return spec, nil
	}

	if s.SandboxURL == "" {
		return spec, fmt.Errorf("%w: this deployment has no sandbox", ErrNotRunnable)
	}
	version, err := s.Store.CurrentAgentVersion(ctx, a.ID)
	if err != nil || version == nil || version.Code == "" {
		return spec, fmt.Errorf("%w: %s has no saved version", ErrNotRunnable, a.Name)
	}
	spec.Endpoint = strings.TrimRight(s.SandboxURL, "/")
	spec.Config = map[string]any{"code": version.Code, "version": version.Version}
	return spec, nil
}

// symbolsFor picks the instruments a market's duels are fought over.
// symbolsFor is the universe a duel is fought over: twenty-five names drawn
// from the challenger's chosen sector by the duel's own seed.
//
// A duel used to be one symbol — AAPL or BTC-USD — which made it largely a coin
// flip on that year of that stock. Choosing what to own is most of the skill,
// so the rating should be measuring it.
func (s *Service) symbolsFor(market elo.Market, sector string, seed int64) []symbolSpec {
	class := "equity"
	if market == elo.Crypto {
		class = "crypto"
	}

	drawn := drawSymbols(s.DataDir, market, sector, seed, DuelSymbols)
	if len(drawn) == 0 {
		// Nothing cached for that sector. Falling back to a single liquid name
		// keeps duels working on a deployment whose cache has not been warmed,
		// rather than failing with nothing to trade.
		fallback := "AAPL"
		if market == elo.Crypto {
			fallback = "BTC-USD"
		}
		return []symbolSpec{{
			Symbol: fallback,
			Path:   filepath.Join(s.DataDir, fallback+"-1d.csv"),
			Class:  class,
		}}
	}

	out := make([]symbolSpec, 0, len(drawn))
	for _, symbol := range drawn {
		out = append(out, symbolSpec{
			Symbol: symbol,
			Path:   filepath.Join(s.DataDir, symbol+"-1d.csv"),
			Class:  class,
		})
	}
	return out
}

func score(outcome string) float64 {
	switch outcome {
	case "challenger_wins":
		return 1
	case "opponent_wins":
		return 0
	default:
		return 0.5
	}
}

// newSeed draws a duel's window.
//
// From crypto/rand rather than the clock: two duels started in the same
// millisecond would otherwise fight over the same window, and a challenger who
// could predict the window could pick an agent tuned to it.
func newSeed() int64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().UnixNano()
	}
	// Positive, because it is stored in a signed column and read back by
	// people.
	return int64(binary.BigEndian.Uint64(b[:]) & math.MaxInt64)
}

func newDuelID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("duel-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("duel-%x", b)
}
