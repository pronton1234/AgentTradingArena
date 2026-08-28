// Package jobs runs queued backtests.
//
// A small worker pool polls the store for queued sessions, claims one
// atomically, shells out to the Rust engine, and writes the result back. The
// queue lives in the database rather than in memory so a restart does not lose
// submitted work, and so more than one server process could share it later
// without changing anything here.
package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/billing"
	"github.com/pronton1234/agent-trading-arena/platform/internal/engineproc"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
	"github.com/pronton1234/agent-trading-arena/platform/internal/universe"
)

// SymbolSpec points the engine at one instrument's data file.
type SymbolSpec struct {
	Symbol string `json:"symbol"`
	Path   string `json:"path"`
	Class  string `json:"class"`
}

// AgentSpec is one competitor in a backtest.
type AgentSpec struct {
	AgentID  uint32          `json:"agent_id"`
	Name     string          `json:"name"`
	Strategy string          `json:"strategy"`
	Config   json.RawMessage `json:"config,omitempty"`
	// nil means "use the platform default, scaled to starting capital".
	RiskLimits json.RawMessage `json:"risk_limits,omitempty"`
	// Where this particular agent is served, when it is not the job's default.
	// A backtest routinely mixes a built-in strategy with somebody's sandboxed
	// Python, so the endpoint belongs to the agent rather than the job.
	Endpoint string `json:"endpoint,omitempty"`
}

// EngineJob is the JSON the Rust engine consumes. Field names match
// arena_sim::backtest::BacktestConfig exactly; schemas/fixtures/backtest_job.json
// is the reference copy.
type EngineJob struct {
	SessionID     string          `json:"session_id"`
	Symbols       []SymbolSpec    `json:"symbols"`
	Interval      string          `json:"interval"`
	From          *string         `json:"from,omitempty"`
	To            *string         `json:"to,omitempty"`
	StartingCash  float64         `json:"starting_cash"`
	FillModel     json.RawMessage `json:"fill_model,omitempty"`
	Agents        []AgentSpec     `json:"agents"`
	WarmupBars    int             `json:"warmup_bars"`
	LLMEveryN     uint64          `json:"llm_every_n"`
	HistoryWindow int             `json:"history_window"`
	AgentURL      string          `json:"agent_url"`
	AgentTimeout  uint64          `json:"agent_timeout_ms"`
}

// Request is what the API accepts. It is deliberately smaller than EngineJob:
// callers name symbols, not file paths, and the queue resolves them.
type Request struct {
	Symbols      []string        `json:"symbols"`
	Interval     string          `json:"interval"`
	From         string          `json:"from,omitempty"`
	To           string          `json:"to,omitempty"`
	StartingCash float64         `json:"starting_cash"`
	Agents       []RequestAgent  `json:"agents"`
	WarmupBars   int             `json:"warmup_bars,omitempty"`
	LLMEveryN    uint64          `json:"llm_every_n,omitempty"`
	FillModel    json.RawMessage `json:"fill_model,omitempty"`

	// OwnerUserID is filled in by the handler from the session cookie, never
	// from the body. It is what a plan's limits are counted against, so a
	// caller who could name it could run on somebody else's allowance.
	OwnerUserID int64 `json:"-"`

	// Universe names a pool the agent chooses from, instead of Symbols naming
	// what it must trade. This is the difference between asking "how does this
	// do on AAPL" and "what would this buy, out of the S&P 500" — the second is
	// the question an actual trading agent faces.
	Universe string `json:"universe,omitempty"`
}

type RequestAgent struct {
	Name     string          `json:"name"`
	Strategy string          `json:"strategy"`
	Config   json.RawMessage `json:"config,omitempty"`
	// Code runs an agent that has not been saved.
	//
	// The builder needs this: the loop is describe, watch, change, watch, and
	// requiring a save between each turn would make every experiment permanent.
	// It runs in the sandbox like any authored agent — the same containment,
	// the same limits — and nothing is stored.
	Code string `json:"code,omitempty"`

	// AgentID names an agent this platform already knows: somebody's authored
	// Python, or a registered webhook. When set, the rest is resolved from
	// storage and the code is sent to the sandbox with every decision.
	//
	// Without this a backtest could only run the four built-in strategies,
	// which made the one thing this site is for — testing the agent you just
	// built — impossible.
	AgentID int64 `json:"agent_id,omitempty"`
}

// Resolver turns a symbol into a local data file, downloading it if needed.
type Resolver interface {
	// ResolveHistory returns the CSV path and the instrument's asset class.
	ResolveHistory(ctx context.Context, symbol, interval string) (path string, class string, err error)
}

type Queue struct {
	store    store.Store
	runner   *engineproc.Runner
	resolver Resolver
	log      *slog.Logger

	agentURL     string
	agentTimeout time.Duration
	sandboxURL   string
	workers      int

	wg   sync.WaitGroup
	stop chan struct{}
	once sync.Once
}

type Options struct {
	Workers      int
	AgentURL     string
	AgentTimeout time.Duration
	// Where user-authored code runs. Empty means authored agents cannot be
	// backtested here, which is better than running a stranger's Python in the
	// same process as everything else.
	SandboxURL string
	Logger     *slog.Logger
}

func NewQueue(st store.Store, runner *engineproc.Runner, resolver Resolver, opts Options) *Queue {
	if opts.Workers < 1 {
		opts.Workers = 1
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Queue{
		store:        st,
		runner:       runner,
		resolver:     resolver,
		log:          opts.Logger,
		agentURL:     opts.AgentURL,
		sandboxURL:   opts.SandboxURL,
		agentTimeout: opts.AgentTimeout,
		workers:      opts.Workers,
		stop:         make(chan struct{}),
	}
}

// Submit validates a request and queues it, returning the new session.
// validateRequest checks and normalises a run before anything is stored.
//
// Extracted from Submit so the rules can be exercised without a database. It
// edits the request in place: a named universe becomes its members, and a
// missing interval or capital becomes the default, so everything downstream
// sees one shape.
func validateRequest(req *Request) error {
	// A named universe resolves to its members. Symbols stays the wire format
	// below this point, so nothing downstream needs to know the difference.
	if req.Universe != "" {
		members, err := universe.Resolve(req.Universe)
		if err != nil {
			return err
		}
		req.Symbols = members
	}

	if len(req.Symbols) == 0 {
		return fmt.Errorf("at least one symbol is required")
	}
	if len(req.Agents) == 0 {
		return fmt.Errorf("at least one agent is required")
	}
	// The cap is on hand-picked baskets, not on universes. Somebody typing ten
	// tickers is choosing a portfolio by hand; naming a universe is asking the
	// agent to choose, which is the point.
	if req.Universe == "" && len(req.Symbols) > 10 {
		return fmt.Errorf(
			"at most 10 hand-picked symbols; name a universe to let the agent choose from more")
	}
	if len(req.Agents) > 12 {
		return fmt.Errorf("at most 12 agents per backtest, got %d", len(req.Agents))
	}
	// Bounds rather than a silent default: somebody who asked for an amount
	// outside the range should be told, not quietly given a different run.
	cash, err := billing.CheckCapital(req.StartingCash)
	if err != nil {
		return err
	}
	req.StartingCash = cash
	if req.Interval == "" {
		req.Interval = "1d"
	}
	switch req.Interval {
	case "1m", "1h", "1d":
	default:
		return fmt.Errorf("interval must be 1m, 1h or 1d; got %q", req.Interval)
	}
	// An agent is identified either by a strategy the platform ships, or by an
	// id it already knows. Requiring a name and a strategy for both rejected
	// every user-authored agent before the job was even built, which made
	// backtesting your own agent impossible.
	seen := map[string]bool{}
	seenID := map[int64]bool{}
	for _, a := range req.Agents {
		if a.AgentID == 0 && a.Code == "" && (a.Name == "" || a.Strategy == "") {
			return fmt.Errorf(
				"each agent needs an agent_id, some code, or a name and a strategy")
		}
		if a.AgentID != 0 {
			if seenID[a.AgentID] {
				return fmt.Errorf("agent %d appears twice", a.AgentID)
			}
			seenID[a.AgentID] = true
			continue
		}
		if seen[a.Name] {
			return fmt.Errorf("duplicate agent name %q", a.Name)
		}
		seen[a.Name] = true
	}

	return nil
}

func (q *Queue) Submit(ctx context.Context, req Request) (*model.Session, error) {
	if err := validateRequest(&req); err != nil {
		return nil, err
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	sess := &model.Session{
		ID:           newSessionID(),
		Kind:         model.SessionBacktest,
		Status:       model.SessionQueued,
		Symbols:      req.Symbols,
		StartingCash: req.StartingCash,
		Config:       payload,
		OwnerUserID:  req.OwnerUserID,
	}
	if err := q.store.CreateSession(ctx, sess); err != nil {
		return nil, err
	}
	q.log.Info("backtest queued", "session", sess.ID, "symbols", req.Symbols, "agents", len(req.Agents))
	return sess, nil
}

// Start launches the worker pool.
func (q *Queue) Start(ctx context.Context) {
	for i := 0; i < q.workers; i++ {
		q.wg.Add(1)
		go q.worker(ctx, i)
	}
}

// Stop signals the workers and waits for in-flight jobs to finish.
func (q *Queue) Stop() {
	q.once.Do(func() { close(q.stop) })
	q.wg.Wait()
}

func (q *Queue) worker(ctx context.Context, id int) {
	defer q.wg.Done()
	// Polling rather than a notification channel: the queue lives in the
	// database so that it survives a restart, and at this scale a half-second
	// poll costs nothing measurable.
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-q.stop:
			return
		case <-ticker.C:
			sess, err := q.store.ClaimQueuedSession(ctx, model.SessionBacktest)
			if err == store.ErrNotFound {
				continue
			}
			if err != nil {
				q.log.Error("claiming a job failed", "worker", id, "err", err)
				continue
			}
			q.run(ctx, sess)
		}
	}
}

func (q *Queue) run(ctx context.Context, sess *model.Session) {
	log := q.log.With("session", sess.ID)
	log.Info("backtest starting")
	started := time.Now()

	fail := func(err error) {
		log.Error("backtest failed", "err", err)
		sess.Status = model.SessionFailed
		sess.Error = err.Error()
		now := time.Now()
		sess.EndedAt = &now
		if err := q.store.UpdateSession(context.WithoutCancel(ctx), sess); err != nil {
			log.Error("recording the failure also failed", "err", err)
		}
	}

	var req Request
	if err := json.Unmarshal(sess.Config, &req); err != nil {
		fail(fmt.Errorf("job config is unreadable: %w", err))
		return
	}

	job, err := q.buildJob(ctx, sess, req)
	if err != nil {
		fail(err)
		return
	}

	// Progress is written back at most a few times a second: the UI polls, and
	// a database write per bar would dominate the run time.
	var lastWrite time.Time
	result, err := q.runner.RunBacktest(ctx, job, func(p engineproc.Progress) {
		switch p.Event {
		case "tick":
			if time.Since(lastWrite) < 400*time.Millisecond {
				return
			}
			lastWrite = time.Now()
			sess.Progress = p.Fraction
			_ = q.store.UpdateSession(ctx, sess)
		case "agent_halted":
			log.Warn("agent halted mid-backtest", "agent", p.AgentName, "reason", p.Reason)
			_ = q.store.AppendEvent(ctx, sess.ID, time.Now().UnixNano(), "agent_halted",
				mustJSON(map[string]any{"agent": p.AgentName, "reason": p.Reason}))
		}
	})
	if err != nil {
		fail(err)
		return
	}

	now := time.Now()
	sess.Status = model.SessionDone
	sess.Progress = 1
	sess.EndedAt = &now
	sess.Result = result
	if err := q.store.UpdateSession(context.WithoutCancel(ctx), sess); err != nil {
		log.Error("saving the result failed", "err", err)
		return
	}
	log.Info("backtest done", "elapsed", time.Since(started).Round(time.Millisecond))
}

func (q *Queue) buildJob(ctx context.Context, sess *model.Session, req Request) (EngineJob, error) {
	job := EngineJob{
		SessionID:     sess.ID,
		Interval:      req.Interval,
		StartingCash:  req.StartingCash,
		WarmupBars:    req.WarmupBars,
		LLMEveryN:     req.LLMEveryN,
		HistoryWindow: 400,
		AgentURL:      q.agentURL,
		AgentTimeout:  uint64(q.agentTimeout / time.Millisecond),
		FillModel:     req.FillModel,
	}
	if job.WarmupBars == 0 {
		job.WarmupBars = 40
	}
	if req.From != "" {
		from := req.From
		job.From = &from
	}
	if req.To != "" {
		to := req.To
		job.To = &to
	}

	for _, symbol := range req.Symbols {
		path, class, err := q.resolver.ResolveHistory(ctx, symbol, req.Interval)
		if err != nil {
			return job, fmt.Errorf("resolving data for %s: %w", symbol, err)
		}
		job.Symbols = append(job.Symbols, SymbolSpec{Symbol: symbol, Path: path, Class: class})
	}

	for i, a := range req.Agents {
		spec, err := q.agentSpec(ctx, uint32(i+1), a)
		if err != nil {
			return job, err
		}
		job.Agents = append(job.Agents, spec)
	}
	return job, nil
}

// agentSpec turns a requested agent into something the engine can call.
//
// A built-in strategy is served by the agent service, which is the engine's
// default endpoint. Anything the user wrote is served by the sandbox, with the
// code travelling in the config — the same arrangement duels use, and the
// reason the engine takes a per-agent endpoint at all.
func (q *Queue) agentSpec(ctx context.Context, id uint32, a RequestAgent) (AgentSpec, error) {
	spec := AgentSpec{AgentID: id, Name: a.Name, Strategy: a.Strategy, Config: a.Config}

	// Unsaved code, from the builder. Runs in the sandbox and is not stored.
	if a.Code != "" {
		if q.sandboxURL == "" {
			return spec, fmt.Errorf("this deployment has nowhere safe to run agent code")
		}
		if spec.Name == "" {
			spec.Name = "draft"
		}
		if spec.Strategy == "" {
			spec.Strategy = "authored"
		}
		spec.Endpoint = strings.TrimRight(q.sandboxURL, "/")
		spec.Config = mustJSON(map[string]any{"code": a.Code, "version": 0})
		return spec, nil
	}

	if a.AgentID == 0 {
		if spec.Strategy == "" {
			return spec, fmt.Errorf("agent %q needs either a strategy or an agent_id", a.Name)
		}
		return spec, nil
	}

	agent, err := q.store.GetAgent(ctx, a.AgentID)
	if err != nil || agent == nil {
		return spec, fmt.Errorf("no such agent: %d", a.AgentID)
	}
	spec.Name = agent.Name
	spec.Strategy = agent.Strategy

	switch agent.Kind {
	case model.KindAuthored:
		if q.sandboxURL == "" {
			return spec, fmt.Errorf(
				"%s is your own code, and this deployment has nowhere safe to run it", agent.Name)
		}
		version, err := q.store.CurrentAgentVersion(ctx, agent.ID)
		if err != nil || version == nil || version.Code == "" {
			return spec, fmt.Errorf("%s has no saved version to run", agent.Name)
		}
		spec.Endpoint = strings.TrimRight(q.sandboxURL, "/")
		// The sandbox is stateless: the code arrives with every decision, so
		// any host can serve it and a rollback takes effect on the next run.
		spec.Config = mustJSON(map[string]any{
			"code":    version.Code,
			"version": version.Version,
		})
	case model.KindWebhook:
		// Webhooks are signed by the platform, so they cannot be called by the
		// engine directly. Duels route them through a proxy; backtests would
		// need the same, and 250 signed round-trips to somebody's laptop is a
		// different kind of slow. Refused clearly rather than half-working.
		return spec, fmt.Errorf(
			"%s is a self-hosted webhook — those compete in duels and the live arena, "+
				"not in backtests", agent.Name)
	default:
		spec.Config = agent.Config
	}
	return spec, nil
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// newSessionID produces a short, sortable, collision-resistant identifier.
// Time-prefixed so the natural sort order is chronological, which makes the
// session list readable without a join.
func newSessionID() string {
	return fmt.Sprintf("bt-%d-%s", time.Now().Unix(), randomSuffix(6))
}

// DataPath is the conventional cache location for one symbol's bars.
func DataPath(dataDir, symbol, interval string) string {
	return marketdata.BarsPath(dataDir, symbol, interval)
}
