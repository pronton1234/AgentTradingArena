// Package arena runs the live paper-trading session.
//
// The loop is: market feeds publish ticks, the engine's book is updated
// continuously, and every tick interval each agent is asked for a decision. The
// market advances on real time rather than waiting for agents, so an agent whose
// model takes eight seconds visibly misses the move — which is realistic, and
// the latency is shown in the UI rather than hidden.
//
// Three responsibilities live here and nowhere else:
//
//   - The clock. Agents never advance time; the market does.
//   - Risk. Every action an agent returns passes internal/risk before it can
//     become an order. An agent cannot talk its way past this because the check
//     runs on the platform side of the boundary.
//   - Durability. Every inbound event goes to an append-only log, so a session
//     is rebuildable by replay.
package arena

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/agents"
	"github.com/pronton1234/agent-trading-arena/platform/internal/calendar"
	"github.com/pronton1234/agent-trading-arena/platform/internal/liveengine"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/risk"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
	"github.com/pronton1234/agent-trading-arena/platform/internal/ws"
)

// Competitor is one agent in the session.
type Competitor struct {
	ID       int64
	EngineID uint32
	Name     string
	Strategy string
	Config   json.RawMessage
	Client   agents.Client
	Limits   risk.Limits

	// Mutable session state.
	mu         sync.RWMutex
	peakEquity float64
	halted     bool
	haltReason string
	notes      []model.StrategyNote
	llmCalls   int
	decisions  int
	// Consecutive failed decisions. A third-party agent that has stopped
	// answering forfeits its place rather than its turn.
	strikes int
}

func (c *Competitor) snapshotState() (peak float64, halted bool, reason string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.peakEquity, c.halted, c.haltReason
}

func (c *Competitor) halt(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.halted = true
	c.haltReason = reason
}

func (c *Competitor) IsHalted() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.halted
}

type Options struct {
	SessionID    string
	TickInterval time.Duration
	StartingCash float64
	BookDepth    int
	// LLM budget: consult the model every Nth tick. 1 is every tick, which is
	// what a live arena wants; a larger number is for long unattended runs.
	LLMEveryNTicks int
	// How long a third-party webhook agent has to answer.
	WebhookTimeout time.Duration
	Logger         *slog.Logger
}

type Arena struct {
	opts     Options
	engine   *liveengine.Client
	store    store.Store
	hub      *ws.Hub
	calendar *calendar.Registry
	catalog  *marketdata.Catalog
	log      *slog.Logger

	instruments []model.Instrument
	competitors []*Competitor
	feeds       []marketdata.Feed
	bars        *barBuilder
	// The shared client for agents running inside our own LangGraph harness.
	hostedClient agents.Client

	mu        sync.RWMutex
	running   bool
	tick      uint64
	tapeSeen  int
	lastSnap  *liveengine.Snapshot
	startedAt time.Time
	// Latest tick per symbol, used to keep the engine's quote current between
	// bar boundaries.
	quotes map[string]model.Tick
	// Volume traded in the last closed interval, per symbol. This is the
	// reference the fill model measures market impact against, and it has to be
	// an *interval's* volume: a feed's running total makes early orders look
	// like they consume the whole market, and the square-root law extrapolates
	// that into fills several percent through the touch.
	intervalVolume map[string]float64
}

func New(
	engine *liveengine.Client,
	st store.Store,
	hub *ws.Hub,
	cal *calendar.Registry,
	catalog *marketdata.Catalog,
	opts Options,
) *Arena {
	if opts.TickInterval <= 0 {
		opts.TickInterval = 30 * time.Second
	}
	if opts.BookDepth <= 0 {
		opts.BookDepth = 12
	}
	if opts.LLMEveryNTicks <= 0 {
		opts.LLMEveryNTicks = 1
	}
	if opts.WebhookTimeout <= 0 {
		opts.WebhookTimeout = 5 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Arena{
		opts: opts, engine: engine, store: st, hub: hub,
		calendar: cal, catalog: catalog, log: opts.Logger,
		bars:           newBarBuilder(),
		quotes:         map[string]model.Tick{},
		intervalVolume: map[string]float64{},
	}
}

// publish sends to the websocket hub, when there is one.
//
// A private live run has no hub: it is one person's agent, and its reasoning
// and fills have no business on the public arena's topics. Making this a no-op
// rather than requiring a hub means "nobody is watching" is an ordinary state
// instead of a nil dereference.
func (a *Arena) publish(topic string, v any) {
	if a.hub == nil {
		return
	}
	a.hub.Publish(topic, v)
}

func (a *Arena) SetHostedClient(c agents.Client)  { a.hostedClient = c }
func (a *Arena) AddFeed(f marketdata.Feed)        { a.feeds = append(a.feeds, f) }
func (a *Arena) AddInstrument(i model.Instrument) { a.instruments = append(a.instruments, i) }
func (a *Arena) AddCompetitor(c *Competitor)      { a.competitors = append(a.competitors, c) }
func (a *Arena) SessionID() string                { return a.opts.SessionID }

func (a *Arena) Running() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.running
}

// Start brings up the engine, registers everything, and runs until ctx ends.
func (a *Arena) Start(ctx context.Context) error {
	if len(a.instruments) == 0 {
		return fmt.Errorf("the arena needs at least one instrument")
	}
	if len(a.competitors) == 0 {
		return fmt.Errorf("the arena needs at least one agent")
	}

	if err := a.engine.Start(ctx); err != nil {
		return fmt.Errorf("starting the engine: %w", err)
	}

	specs := make([]liveengine.InstrumentSpec, 0, len(a.instruments))
	for _, i := range a.instruments {
		specs = append(specs, liveengine.InstrumentSpec{
			Symbol: i.Symbol, Class: string(i.Class), Venue: i.Venue,
			TickSize: i.TickSize, LotSize: i.LotSize,
			Expiry: i.Expiry, EventTitle: i.EventTitle,
		})
	}
	// Tell the fill model how long an interval is. Volatility is annualised and
	// the reference volume is one interval's; without this the two are in
	// different units and impact is overstated by the square root of this
	// number — a factor of a thousand on a 30-second tick.
	periodsPerYear := (365 * 24 * time.Hour).Seconds() / a.opts.TickInterval.Seconds()
	fillModel, err := json.Marshal(map[string]any{"periods_per_year": periodsPerYear})
	if err != nil {
		return fmt.Errorf("encoding the fill model: %w", err)
	}

	// Cash enforcement stays off in the engine: the Go risk layer owns that
	// policy and can express it more precisely (exposure caps, per-instrument
	// limits) than a simple cash check.
	if err := a.engine.Init(specs, fillModel, false); err != nil {
		return fmt.Errorf("initialising the engine: %w", err)
	}
	a.log.Info("fill model configured", "periods_per_year", int64(periodsPerYear))

	for _, c := range a.competitors {
		if err := a.engine.RegisterAgent(c.EngineID, a.opts.StartingCash); err != nil {
			return fmt.Errorf("registering %s: %w", c.Name, err)
		}
		c.peakEquity = a.opts.StartingCash
		if len(c.Limits.AllowedSymbols) == 0 {
			symbols := make([]string, 0, len(a.instruments))
			for _, i := range a.instruments {
				symbols = append(symbols, i.Symbol)
			}
			c.Limits = risk.DefaultLimits(a.opts.StartingCash, symbols)
		}
	}

	session := &model.Session{
		ID:           a.opts.SessionID,
		Kind:         model.SessionLive,
		Status:       model.SessionRunning,
		StartingCash: a.opts.StartingCash,
	}
	for _, i := range a.instruments {
		session.Symbols = append(session.Symbols, i.Symbol)
	}
	now := time.Now()
	session.StartedAt = &now
	if err := a.store.CreateSession(ctx, session); err != nil {
		a.log.Warn("could not persist the live session", "err", err)
	}

	a.mu.Lock()
	a.running = true
	a.startedAt = now
	a.mu.Unlock()

	a.log.Info("arena started",
		"session", a.opts.SessionID,
		"instruments", len(a.instruments),
		"agents", len(a.competitors),
		"tick", a.opts.TickInterval)

	ticks := make(chan model.Tick, 4096)
	var wg sync.WaitGroup
	for _, feed := range a.feeds {
		wg.Add(1)
		go func(f marketdata.Feed) {
			defer wg.Done()
			if err := f.Run(ctx, ticks); err != nil && ctx.Err() == nil {
				a.log.Error("feed stopped", "feed", f.Name(), "err", err)
			}
		}(feed)
	}

	a.loop(ctx, ticks)

	wg.Wait()
	a.mu.Lock()
	a.running = false
	a.mu.Unlock()

	session.Status = model.SessionDone
	ended := time.Now()
	session.EndedAt = &ended
	if err := a.store.UpdateSession(context.WithoutCancel(ctx), session); err != nil {
		a.log.Warn("could not close out the session record", "err", err)
	}
	return a.engine.Close()
}

// loop consumes ticks continuously and fires an agent round every interval.
func (a *Arena) loop(ctx context.Context, ticks <-chan model.Tick) {
	ticker := time.NewTicker(a.opts.TickInterval)
	defer ticker.Stop()

	// Push quotes into the engine on their own faster cadence. The book must
	// track the market between agent rounds, otherwise a resting order would
	// be matched against a price that is half a minute stale.
	quotePush := time.NewTicker(2 * time.Second)
	defer quotePush.Stop()

	// Newly registered agents join without a restart. Slower than the tick
	// because registration is a human-speed event.
	admission := time.NewTicker(20 * time.Second)
	defer admission.Stop()

	for {
		select {
		case <-ctx.Done():
			a.log.Info("arena stopping")
			return

		case t := <-ticks:
			a.ingest(t)

		case <-quotePush.C:
			a.pushQuotes(ctx)

		case <-admission.C:
			a.admitNewAgents(ctx)

		case <-ticker.C:
			a.pushQuotes(ctx)
			a.runRound(ctx)
		}
	}
}

// ingest records a tick and broadcasts it. Cheap by design: this runs on every
// message from every feed.
func (a *Arena) ingest(t model.Tick) {
	// Respect the trading calendar over whatever the feed claims. A polled
	// equity quote keeps returning the last print long after the close.
	if inst, ok := a.catalog.Get(t.Symbol); ok && inst.CalendarID != "" {
		t.Open = a.calendar.Get(inst.CalendarID).SessionAt(time.Now()).Open
	}

	a.mu.Lock()
	a.quotes[t.Symbol] = t
	a.mu.Unlock()

	a.bars.add(t)
	a.publish(ws.TopicPrices+":"+t.Symbol, t)
}

// pushQuotes forwards the latest quote per symbol into the engine, reseeding
// its synthetic liquidity around the current market.
func (a *Arena) pushQuotes(ctx context.Context) {
	a.mu.RLock()
	quotes := make([]model.Tick, 0, len(a.quotes))
	for _, t := range a.quotes {
		quotes = append(quotes, t)
	}
	volumes := make(map[string]float64, len(a.intervalVolume))
	for symbol, v := range a.intervalVolume {
		volumes[symbol] = v
	}
	a.mu.RUnlock()

	for _, t := range quotes {
		// The last closed interval's volume, not the tick's running total.
		// Zero is fine and meaningful: a market that traded nothing gets no
		// impact term rather than an unbounded one.
		volume := volumes[t.Symbol]
		if err := a.engine.UpdateMarket(t.Symbol, t.TsNano, t.Bid, t.Ask, t.Last, volume, t.Open); err != nil {
			a.log.Warn("engine rejected a quote", "symbol", t.Symbol, "err", err)
		}
	}
}

// runRound is one decision cycle across every agent.
func (a *Arena) runRound(ctx context.Context) {
	a.mu.Lock()
	a.tick++
	tick := a.tick
	a.mu.Unlock()

	// Close the interval's bars and hand them to the engine, which computes the
	// indicators every agent will see.
	for _, bar := range a.bars.harvest() {
		if err := a.engine.PushBar(bar.Symbol, bar.Ts, bar.Open, bar.High, bar.Low, bar.Close, bar.Volume); err != nil {
			a.log.Debug("could not push a bar", "symbol", bar.Symbol, "err", err)
		}
		// Smooth the impact reference across intervals. A single quiet bar
		// should not make the next order look enormous, and a single busy one
		// should not make it free.
		a.mu.Lock()
		previous := a.intervalVolume[bar.Symbol]
		if previous <= 0 {
			a.intervalVolume[bar.Symbol] = bar.Volume
		} else {
			a.intervalVolume[bar.Symbol] = 0.7*previous + 0.3*bar.Volume
		}
		a.mu.Unlock()
	}
	a.pushQuotes(ctx)

	a.mu.RLock()
	seen := a.tapeSeen
	a.mu.RUnlock()

	snap, err := a.engine.Snapshot(a.opts.BookDepth, seen)
	if err != nil {
		a.log.Error("snapshot failed; skipping this round", "err", err)
		return
	}

	a.mu.Lock()
	a.tapeSeen = snap.TapeLen
	a.lastSnap = snap
	a.mu.Unlock()

	for _, i := range snap.Instruments {
		if i.Book != nil {
			a.publish(ws.TopicBook+":"+i.Symbol, i.Book)
		}
	}
	if len(snap.Trades) > 0 {
		a.publish(ws.TopicTrades, snap.Trades)
		a.persistTrades(ctx, snap.Trades)
	}

	allowLLM := tick%uint64(a.opts.LLMEveryNTicks) == 0

	// Agents decide concurrently. They are independent, and running them in
	// series would mean the last agent sees a market the first one already
	// moved — a systematic ordering advantage that has nothing to do with skill.
	a.mu.RLock()
	competitors := append([]*Competitor(nil), a.competitors...)
	a.mu.RUnlock()

	var wg sync.WaitGroup
	results := make([]roundResult, len(competitors))
	for i, c := range competitors {
		if c.IsHalted() {
			continue
		}
		wg.Add(1)
		go func(idx int, comp *Competitor) {
			defer wg.Done()
			results[idx] = a.decide(ctx, comp, snap, tick, allowLLM)
		}(i, c)
	}
	wg.Wait()

	// Orders are applied in series, because they all hit one book and the
	// engine's protocol is request/response over a single pipe.
	for i, res := range results {
		if res.competitor == nil {
			continue
		}
		a.applyDecision(ctx, competitors[i], res, tick)
	}

	a.publishLeaderboard(ctx)
	a.persistEquity(ctx, snap)
}

type roundResult struct {
	competitor *Competitor
	decision   agents.Decision
	bundle     decisionBundle
}

// decide builds one agent's bundle and asks it for a decision.
func (a *Arena) decide(ctx context.Context, c *Competitor, snap *liveengine.Snapshot, tick uint64, allowLLM bool) roundResult {
	state := findAgentState(snap, c.EngineID)
	if state == nil {
		return roundResult{}
	}

	// Evaluate the kill-switch before asking. An agent past its drawdown limit
	// is halted whether or not it would have traded — an agent that blows up
	// and then freezes must not escape the limit by going quiet.
	peak, _, _ := c.snapshotState()
	if state.Equity > peak {
		c.mu.Lock()
		c.peakEquity = state.Equity
		c.mu.Unlock()
		peak = state.Equity
	}
	if verdict, halted := risk.CheckDrawdown(c.Limits, risk.State{
		Equity: state.Equity, PeakEquity: peak,
	}); halted {
		a.haltCompetitor(ctx, c, verdict.Detail, tick)
		return roundResult{}
	}

	bundle := a.buildBundle(c, snap, state, tick, allowLLM)

	// A per-decision deadline. In a live arena a slow agent forfeits its turn;
	// the market does not wait, and neither do the other competitors.
	callCtx, cancel := context.WithTimeout(ctx, a.opts.TickInterval)
	defer cancel()
	decision := c.Client.Decide(callCtx, bundle)

	c.mu.Lock()
	c.decisions++
	if decision.Reasoning.UsedLLM {
		c.llmCalls++
	}
	c.mu.Unlock()

	// A failed call costs a strike; a good one clears the count. Three in a row
	// and a third-party agent forfeits its place in the session.
	a.recordOutcome(ctx, c, decision.Error != nil)

	return roundResult{competitor: c, decision: decision, bundle: bundle}
}

// applyDecision runs an agent's actions through the risk gate and the engine.
func (a *Arena) applyDecision(ctx context.Context, c *Competitor, res roundResult, tick uint64) {
	snap := res.bundle
	decision := res.decision

	var actionLabels, rejectionLabels []string
	var ordersThisTick uint32

	state := snap.state
	for _, action := range decision.Actions {
		switch action.Type {
		case "hold":
			actionLabels = append(actionLabels, "hold")

		case "write_note":
			actionLabels = append(actionLabels, "note: "+action.Note)
			note := model.StrategyNote{
				SessionID: a.opts.SessionID, AgentID: c.ID,
				TsNano: time.Now().UnixNano(), Note: action.Note, Tag: action.Tag,
			}
			c.mu.Lock()
			c.notes = append(c.notes, note)
			// Bounded: an agent that writes a note every tick would otherwise
			// send a megabyte of its own history back to itself.
			if len(c.notes) > 40 {
				c.notes = c.notes[len(c.notes)-40:]
			}
			c.mu.Unlock()
			if err := a.store.AppendNote(ctx, note); err != nil {
				a.log.Debug("could not persist a note", "err", err)
			}

		case "cancel_order":
			actionLabels = append(actionLabels, fmt.Sprintf("cancel #%d", action.OrderID))
			if err := a.engine.Cancel(c.EngineID, action.OrderID); err != nil {
				rejectionLabels = append(rejectionLabels, "cancel failed: "+err.Error())
			}

		case "place_order":
			label := fmt.Sprintf("%s %.6g %s (%s", action.Side, action.Qty, action.Symbol, action.OrderType)
			if action.LimitPrice != nil {
				label += fmt.Sprintf(" @ %.4f", *action.LimitPrice)
			}
			actionLabels = append(actionLabels, label+")")

			inst := findInstrument(snap.snapshot, action.Symbol)
			if inst == nil {
				rejectionLabels = append(rejectionLabels, action.Symbol+" is not in this arena")
				continue
			}
			reference := inst.Ask
			if action.Side == "sell" {
				reference = inst.Bid
			}

			verdict := risk.Check(c.Limits, risk.State{
				Equity:         state.Equity,
				PeakEquity:     mustPeak(c),
				GrossExposure:  state.GrossExposure,
				PositionQty:    positionQty(state, action.Symbol),
				OrdersThisTick: ordersThisTick,
				Halted:         c.IsHalted(),
			}, risk.Order{
				Symbol:         action.Symbol,
				Side:           action.Side,
				Qty:            action.Qty,
				ReferencePrice: reference,
				MidPrice:       inst.Mid,
				LimitPrice:     action.LimitPrice,
				MarketOpen:     inst.IsOpen,
			})

			switch {
			case verdict.Halt:
				rejectionLabels = append(rejectionLabels, verdict.Detail)
				a.haltCompetitor(ctx, c, verdict.Detail, tick)
				goto done
			case !verdict.Allowed():
				rejectionLabels = append(rejectionLabels, verdict.Detail)
			default:
				ordersThisTick++
				out, err := a.engine.Submit(c.EngineID, action.Symbol, action.Side,
					action.Qty, action.OrderType, action.LimitPrice, action.TIF)
				if err != nil {
					rejectionLabels = append(rejectionLabels, "engine: "+err.Error())
					continue
				}
				if len(out.Rejected) > 0 && string(out.Rejected) != "null" {
					rejectionLabels = append(rejectionLabels, "engine rejected: "+string(out.Rejected))
				}
				a.persistFills(ctx, c, out.Fills)
			}
		}
	}

done:
	if decision.Error != nil {
		rejectionLabels = append(rejectionLabels, "agent error: "+*decision.Error)
	}

	// Empty slices, never nil: a nil slice marshals to JSON `null`, and a
	// browser that assumed an array is what it says it is then crashes.
	if actionLabels == nil {
		actionLabels = []string{}
	}
	if rejectionLabels == nil {
		rejectionLabels = []string{}
	}

	event := model.ReasoningEvent{
		SessionID:   a.opts.SessionID,
		AgentID:     c.ID,
		AgentName:   c.Name,
		TsNano:      time.Now().UnixNano(),
		Tick:        tick,
		Thesis:      decision.Reasoning.Thesis,
		Explanation: decision.Reasoning.Explanation,
		Confidence:  decision.Reasoning.Confidence,
		Signals:     decision.Reasoning.Signals,
		DecidedBy:   decision.Reasoning.DecidedBy,
		UsedLLM:     decision.Reasoning.UsedLLM,
		Model:       decision.Reasoning.Model,
		LatencyMs:   decision.LatencyMs,
		Actions:     actionLabels,
		Rejections:  rejectionLabels,
	}
	a.publish(ws.TopicReasoning, event)
	if err := a.store.AppendReasoning(ctx, []model.ReasoningEvent{event}); err != nil {
		a.log.Debug("could not persist reasoning", "err", err)
	}
}

func (a *Arena) haltCompetitor(ctx context.Context, c *Competitor, reason string, tick uint64) {
	if c.IsHalted() {
		return
	}
	c.halt(reason)
	a.log.Warn("agent halted", "agent", c.Name, "reason", reason)

	// Pull its resting quotes: a halted agent that still has orders in the book
	// can still be filled.
	if err := a.engine.Halt(c.EngineID); err != nil {
		a.log.Error("could not flatten a halted agent", "agent", c.Name, "err", err)
	}
	if err := a.store.UpdateAgentStatus(ctx, c.ID, model.StatusHalted); err != nil {
		a.log.Debug("could not record the halt", "err", err)
	}

	event := model.ReasoningEvent{
		SessionID: a.opts.SessionID, AgentID: c.ID, AgentName: c.Name,
		TsNano: time.Now().UnixNano(), Tick: tick,
		Thesis: "halted", Explanation: reason, DecidedBy: "risk",
		Actions: []string{}, Rejections: []string{reason},
	}
	a.publish(ws.TopicReasoning, event)
	_ = a.store.AppendReasoning(ctx, []model.ReasoningEvent{event})
	_ = a.store.AppendEvent(ctx, a.opts.SessionID, time.Now().UnixNano(), "agent_halted",
		mustJSON(map[string]any{"agent": c.Name, "reason": reason}))
}

// --- persistence -----------------------------------------------------------

func (a *Arena) persistFills(ctx context.Context, c *Competitor, fills []liveengine.Fill) {
	if len(fills) == 0 {
		return
	}
	rows := make([]model.Fill, 0, len(fills))
	for _, f := range fills {
		rows = append(rows, model.Fill{
			SessionID: a.opts.SessionID, AgentID: c.ID, TsNano: f.Ts,
			Symbol: f.Symbol, Side: f.Side, Qty: f.Qty, Price: f.Price,
			Fee: f.Fee, RealizedPnL: f.RealizedPnL, VsAgent: f.VsAgent,
		})
	}
	if err := a.store.AppendFills(ctx, rows); err != nil {
		a.log.Warn("could not persist fills", "err", err)
	}
}

func (a *Arena) persistTrades(ctx context.Context, trades []liveengine.Trade) {
	for _, t := range trades {
		_ = a.store.AppendEvent(ctx, a.opts.SessionID, t.Ts, "trade", mustJSON(t))
	}
}

func (a *Arena) persistEquity(ctx context.Context, snap *liveengine.Snapshot) {
	a.mu.RLock()
	competitors := append([]*Competitor(nil), a.competitors...)
	a.mu.RUnlock()

	points := make([]model.EquityPoint, 0, len(competitors))
	now := time.Now().UnixNano()
	for _, c := range competitors {
		state := findAgentState(snap, c.EngineID)
		if state == nil {
			continue
		}
		peak := mustPeak(c)
		drawdown := 0.0
		if peak > 0 {
			drawdown = (peak - state.Equity) / peak
		}
		points = append(points, model.EquityPoint{
			SessionID: a.opts.SessionID, AgentID: c.ID, TsNano: now,
			Equity: state.Equity, Cash: state.Cash,
			GrossExposure: state.GrossExposure, Drawdown: drawdown,
		})
	}
	if err := a.store.AppendEquity(ctx, points); err != nil {
		a.log.Debug("could not persist equity", "err", err)
	}
}

// --- views -----------------------------------------------------------------

func (a *Arena) Leaderboard() []model.LeaderboardRow {
	a.mu.RLock()
	snap := a.lastSnap
	competitors := append([]*Competitor(nil), a.competitors...)
	a.mu.RUnlock()

	// Before the first tick there is no engine snapshot yet. Show the field at
	// its starting capital rather than an empty board: at a 30-second tick an
	// empty leaderboard reads as "this is broken" for the first half-minute.
	if snap == nil {
		rows := make([]model.LeaderboardRow, 0, len(competitors))
		for i, c := range competitors {
			rows = append(rows, model.LeaderboardRow{
				AgentID: c.ID, AgentName: c.Name, Strategy: c.Strategy,
				Equity: a.opts.StartingCash, Status: model.StatusActive, Rank: i + 1,
			})
		}
		return rows
	}

	rows := make([]model.LeaderboardRow, 0, len(competitors))
	for _, c := range competitors {
		state := findAgentState(snap, c.EngineID)
		if state == nil {
			continue
		}
		peak, halted, _ := c.snapshotState()
		status := model.StatusActive
		if halted {
			status = model.StatusHalted
		}
		drawdown := 0.0
		if peak > 0 {
			drawdown = (peak - state.Equity) / peak
		}
		returnFrac := 0.0
		if state.StartingCash > 0 {
			returnFrac = state.Equity/state.StartingCash - 1
		}
		rows = append(rows, model.LeaderboardRow{
			AgentID: c.ID, AgentName: c.Name, Strategy: c.Strategy,
			Equity: state.Equity, ReturnFrac: returnFrac,
			RealizedPnL: state.RealizedPnL, MaxDrawdown: drawdown,
			NumTrades: int64(state.RoundTrips), AgentVsAgent: int64(state.AgentVsAgentFills),
			Status: status,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Equity > rows[j].Equity })
	for i := range rows {
		rows[i].Rank = i + 1
	}
	return rows
}

func (a *Arena) publishLeaderboard(ctx context.Context) {
	a.publish(ws.TopicLeaderboard, a.Leaderboard())
}

// Snapshot is the REST view of the arena right now.
func (a *Arena) Snapshot() any {
	a.mu.RLock()
	snap := a.lastSnap
	tick := a.tick
	started := a.startedAt
	running := a.running
	competitors := append([]*Competitor(nil), a.competitors...)
	a.mu.RUnlock()

	agentsOut := make([]map[string]any, 0, len(competitors))
	for _, c := range competitors {
		c.mu.RLock()
		entry := map[string]any{
			"agent_id": c.ID, "name": c.Name, "strategy": c.Strategy,
			"halted": c.halted, "halt_reason": c.haltReason,
			"llm_calls": c.llmCalls, "decisions": c.decisions,
			"limits": c.Limits,
		}
		c.mu.RUnlock()
		if snap != nil {
			if state := findAgentState(snap, c.EngineID); state != nil {
				entry["equity"] = state.Equity
				entry["cash"] = state.Cash
				entry["positions"] = state.Positions
				entry["open_orders"] = state.OpenOrders
				entry["recent_trades"] = state.RecentTrades
				entry["realized_pnl"] = state.RealizedPnL
				entry["unrealized_pnl"] = state.UnrealizedPnL
			}
		}
		agentsOut = append(agentsOut, entry)
	}

	out := map[string]any{
		"running":       running,
		"session_id":    a.opts.SessionID,
		"tick":          tick,
		"tick_interval": a.opts.TickInterval.String(),
		"started_at":    started,
		"starting_cash": a.opts.StartingCash,
		"agents":        agentsOut,
		"leaderboard":   a.Leaderboard(),
	}
	if snap != nil {
		out["instruments"] = snap.Instruments
		out["ts"] = snap.Ts
	}
	return out
}

// --- helpers ---------------------------------------------------------------

func findAgentState(snap *liveengine.Snapshot, engineID uint32) *liveengine.AgentState {
	for i := range snap.Agents {
		if snap.Agents[i].AgentID == engineID {
			return &snap.Agents[i]
		}
	}
	return nil
}

func findInstrument(snap *liveengine.Snapshot, symbol string) *liveengine.InstrumentState {
	for i := range snap.Instruments {
		if snap.Instruments[i].Symbol == symbol {
			return &snap.Instruments[i]
		}
	}
	return nil
}

func positionQty(state *liveengine.AgentState, symbol string) float64 {
	for _, p := range state.Positions {
		if p.Symbol == symbol {
			return p.Qty
		}
	}
	return 0
}

func mustPeak(c *Competitor) float64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.peakEquity
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}
