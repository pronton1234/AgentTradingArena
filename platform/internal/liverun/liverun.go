// Package liverun trades one person's agent against real prices, with paper
// money, for a bounded stretch of time.
//
// This is the expensive thing on the platform. A backtest is a job that
// finishes; a live run is a machine doing work continuously — a sandboxed
// decision every tick, for up to a week — so everything here is bounded on
// purpose: who may start one, how many at once, how long it lasts, how often it
// thinks, and how many exist across the whole deployment.
//
// Each run gets its own engine process and its own arena. They share nothing,
// which costs a subprocess per run and buys the property that one person's
// agent cannot see, move, or crash another's.
package liverun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/arena"
	"github.com/pronton1234/agent-trading-arena/platform/internal/calendar"
	"github.com/pronton1234/agent-trading-arena/platform/internal/liveengine"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/sandbox"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

const (
	// MaxDuration is how long a run lasts before it stops itself.
	//
	// A week is long enough to cross weekends, earnings and a Fed meeting —
	// enough weather to learn something — and short enough that an agent
	// somebody started and forgot is not still costing money next quarter.
	MaxDuration = 7 * 24 * time.Hour

	// MinTick and MaxTick bound how often an agent decides.
	//
	// Below a minute the cost is real and the benefit is not: a strategy
	// reading daily indicators does not become better at one-second
	// resolution. Above fifteen minutes it stops feeling live.
	MinTick     = time.Minute
	MaxTick     = 15 * time.Minute
	DefaultTick = 5 * time.Minute

	// MaxSymbols per run. More than a handful and each one gets too little of
	// the account to say anything.
	MaxSymbols = 5

	// MaxConcurrent across the whole deployment, regardless of who is paying.
	// Every run is an engine subprocess and a stream of sandbox calls; this is
	// the number that stops a busy week from taking the machine down.
	MaxConcurrent = 24
)

var (
	ErrTooMany      = fmt.Errorf("the platform is at its limit for live agents; try again shortly")
	ErrNoSandbox    = fmt.Errorf("this deployment cannot run agent code")
	ErrNoInstrument = fmt.Errorf("pick at least one market")
)

// Options is what the supervisor needs to build a run.
type Options struct {
	EnginePath string
	SandboxURL string
	// How long one decision gets. Generous compared to a duel: nobody is
	// waiting on a live tick, and a slow answer is better than a lost one.
	DecisionTimeout time.Duration
	Catalog         *marketdata.Catalog
	Calendar        *calendar.Registry
	// Feeds are rebuilt per run rather than shared: a feed is a stateful
	// subscription, and two arenas reading one would each see half the ticks.
	NewFeeds func(symbols []string) ([]marketdata.Feed, []model.Instrument, error)
	Log      *slog.Logger
}

// Service supervises every live run on this machine.
type Service struct {
	Store store.Store
	Opts  Options

	mu      sync.Mutex
	running map[string]*handle
}

type handle struct {
	run    model.LiveRun
	cancel context.CancelFunc
	arena  *arena.Arena
	engine *liveengine.Client
}

func New(st store.Store, opts Options) *Service {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.DecisionTimeout <= 0 {
		opts.DecisionTimeout = 30 * time.Second
	}
	return &Service{Store: st, Opts: opts, running: map[string]*handle{}}
}

// Available reports whether live runs can happen here at all.
func (s *Service) Available() error {
	if s.Opts.EnginePath == "" {
		return fmt.Errorf("no engine binary is configured")
	}
	if s.Opts.SandboxURL == "" {
		return ErrNoSandbox
	}
	return nil
}

// Request is what somebody asks for.
type Request struct {
	Symbols      []string
	StartingCash float64
	Tick         time.Duration
	Public       bool
}

// Normalise fills in defaults and refuses what cannot work.
//
// Done before anything is stored, so a rejected request leaves nothing behind.
func (r *Request) Normalise() error {
	seen := map[string]bool{}
	clean := make([]string, 0, len(r.Symbols))
	for _, sym := range r.Symbols {
		sym = strings.ToUpper(strings.TrimSpace(sym))
		if sym == "" || seen[sym] {
			continue
		}
		seen[sym] = true
		clean = append(clean, sym)
	}
	if len(clean) == 0 {
		return ErrNoInstrument
	}
	if len(clean) > MaxSymbols {
		return fmt.Errorf("at most %d markets in one live run, got %d", MaxSymbols, len(clean))
	}
	r.Symbols = clean

	if r.Tick == 0 {
		r.Tick = DefaultTick
	}
	if r.Tick < MinTick || r.Tick > MaxTick {
		return fmt.Errorf("decide every %s to %s; %s is outside that",
			MinTick, MaxTick, r.Tick)
	}
	return nil
}

// Start puts an agent to work and returns its record.
func (s *Service) Start(ctx context.Context, owner *model.User, agent *model.Agent, code string, req Request) (*model.LiveRun, error) {
	if err := s.Available(); err != nil {
		return nil, err
	}
	if err := req.Normalise(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(code) == "" {
		return nil, fmt.Errorf("%s has no saved version to run", agent.Name)
	}

	s.mu.Lock()
	atCapacity := len(s.running) >= MaxConcurrent
	s.mu.Unlock()
	if atCapacity {
		return nil, ErrTooMany
	}

	now := time.Now()
	run := &model.LiveRun{
		ID:           newRunID(),
		OwnerUserID:  owner.ID,
		AgentID:      agent.ID,
		AgentName:    agent.Name,
		Symbols:      req.Symbols,
		StartingCash: req.StartingCash,
		TickSeconds:  int(req.Tick.Seconds()),
		Status:       model.LiveRunning,
		Public:       req.Public,
		CreatedAt:    now,
		ExpiresAt:    now.Add(MaxDuration),
	}
	if err := s.Store.CreateLiveRun(ctx, run); err != nil {
		return nil, err
	}

	if err := s.launch(run, agent, code); err != nil {
		_ = s.Store.FinishLiveRun(context.WithoutCancel(ctx), run.ID, model.LiveFailed, err.Error())
		return nil, err
	}
	return run, nil
}

// launch builds the arena for one run and sets it going.
func (s *Service) launch(run *model.LiveRun, agent *model.Agent, code string) error {
	feeds, instruments, err := s.Opts.NewFeeds(run.Symbols)
	if err != nil {
		return err
	}
	if len(instruments) == 0 {
		return fmt.Errorf("none of those markets could be followed live")
	}

	engine := liveengine.New(s.Opts.EnginePath, s.Opts.Log)
	// Detached from the request that created it: a run outlives the HTTP call
	// that started it by up to a week.
	ctx, cancel := context.WithTimeout(context.Background(), MaxDuration)

	if err := engine.Start(ctx); err != nil {
		cancel()
		return fmt.Errorf("starting the engine: %w", err)
	}

	a := arena.New(engine, s.Store, nil, s.Opts.Calendar, s.Opts.Catalog, arena.Options{
		SessionID:    run.ID,
		TickInterval: time.Duration(run.TickSeconds) * time.Second,
		StartingCash: run.StartingCash,
		// One decision per tick. A live run already ticks slowly enough that
		// skipping model calls would mostly mean skipping the agent.
		LLMEveryNTicks: 1,
		Logger:         s.Opts.Log.With("live_run", run.ID),
	})
	for _, f := range feeds {
		a.AddFeed(f)
	}
	for _, inst := range instruments {
		a.AddInstrument(inst)
	}
	a.AddCompetitor(&arena.Competitor{
		ID:       agent.ID,
		EngineID: 1,
		Name:     agent.Name,
		Strategy: agent.Strategy,
		Config:   json.RawMessage(`{}`),
		Client: &sandbox.Agent{
			ID:     agent.ID,
			Name:   agent.Name,
			Code:   code,
			Client: sandbox.New(s.Opts.SandboxURL, s.Opts.DecisionTimeout, s.Opts.Log),
			Budget: s.Opts.DecisionTimeout,
		},
	})

	s.mu.Lock()
	s.running[run.ID] = &handle{run: *run, cancel: cancel, arena: a, engine: engine}
	s.mu.Unlock()

	go s.supervise(ctx, cancel, *run, a, engine)
	return nil
}

// supervise runs the arena and records how it ended.
func (s *Service) supervise(ctx context.Context, cancel context.CancelFunc, run model.LiveRun, a *arena.Arena, engine *liveengine.Client) {
	defer cancel()
	defer func() {
		_ = engine.Close()
		s.mu.Lock()
		delete(s.running, run.ID)
		s.mu.Unlock()
	}()

	err := a.Start(ctx)

	// Whatever happened, the record has to reflect it: a row left saying
	// "running" after the process that was running it has gone is a row that
	// will be counted against somebody's limit forever.
	finish := context.WithoutCancel(ctx)
	switch {
	case err != nil && ctx.Err() == nil:
		s.Opts.Log.Error("live run failed", "run", run.ID, "err", err)
		_ = s.Store.FinishLiveRun(finish, run.ID, model.LiveFailed, err.Error())
	case time.Now().After(run.ExpiresAt.Add(-time.Minute)):
		s.Opts.Log.Info("live run reached its limit", "run", run.ID)
		_ = s.Store.FinishLiveRun(finish, run.ID, model.LiveExpired, "")
	default:
		s.Opts.Log.Info("live run stopped", "run", run.ID)
		_ = s.Store.FinishLiveRun(finish, run.ID, model.LiveStopped, "")
	}
}

// Stop ends a run early.
func (s *Service) Stop(ctx context.Context, id string) error {
	s.mu.Lock()
	h, ok := s.running[id]
	s.mu.Unlock()
	if ok {
		h.cancel()
		return nil
	}
	// Not running here. It may have been started before a restart, in which
	// case the record is stale and stopping it means correcting the record.
	return s.Store.FinishLiveRun(ctx, id, model.LiveStopped, "")
}

// Running reports whether a run is live on this machine right now.
func (s *Service) Running(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.running[id]
	return ok
}

// Reconcile corrects the record at boot.
//
// A run cannot survive a restart: its engine process died with the platform and
// the arena's in-memory book went with it. Resuming would be a lie about
// continuity, so they are ended honestly instead — and, crucially, stop being
// counted against their owner's limit.
func (s *Service) Reconcile(ctx context.Context) error {
	runs, err := s.Store.ListRunningLiveRuns(ctx)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if err := s.Store.FinishLiveRun(ctx, r.ID, model.LiveStopped,
			"the platform restarted while this was running"); err != nil {
			return err
		}
	}
	if len(runs) > 0 {
		s.Opts.Log.Info("closed live runs left by a restart", "count", len(runs))
	}
	return nil
}

// Snapshot is the current state of a run, for its owner's page.
func (s *Service) Snapshot(id string) any {
	s.mu.Lock()
	h, ok := s.running[id]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	return h.arena.Snapshot()
}

// newRunID identifies a run in logs and URLs.
func newRunID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		// A collision here would mix two people's runs together, so a broken
		// random source is a reason to stop rather than to carry on with a
		// predictable id.
		panic("live run id: " + err.Error())
	}
	return fmt.Sprintf("live-%d-%s", time.Now().Unix(), hex.EncodeToString(b[:]))
}
