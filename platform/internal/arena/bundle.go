package arena

import (
	"encoding/json"

	"github.com/pronton1234/agent-trading-arena/platform/internal/liveengine"
	"github.com/pronton1234/agent-trading-arena/platform/internal/risk"
)

// decisionBundle is what an agent receives, and it is deliberately the *same*
// structure the Rust backtest engine sends.
//
// That identity is the point. Agent code reads one shape of input whether it is
// replaying 2023 or trading this minute, so a strategy cannot behave differently
// because it noticed which one it was in. `schemas/fixtures/decision_request.json`
// is the reference copy, and the Rust and Python test suites both validate
// against it.
type decisionBundle struct {
	SessionID     string             `json:"session_id"`
	AgentID       uint32             `json:"agent_id"`
	AgentName     string             `json:"agent_name"`
	Strategy      string             `json:"strategy"`
	Mode          string             `json:"mode"`
	Ts            int64              `json:"ts"`
	Tick          uint64             `json:"tick"`
	Instruments   []instrumentView   `json:"instruments"`
	Quotes        []quoteView        `json:"quotes"`
	History       [][2]any           `json:"history"`
	Technicals    [][2]any           `json:"technicals"`
	Books         []bookView         `json:"books"`
	Portfolio     portfolioView      `json:"portfolio"`
	OpenOrders    []openOrderView    `json:"open_orders"`
	RecentTrades  []tradeView        `json:"recent_trades"`
	RiskLimits    risk.Limits        `json:"risk_limits"`
	PublicTrades  []publicTradeView  `json:"public_trades"`
	Leaderboard   []leaderboardEntry `json:"leaderboard"`
	StrategyNotes []noteView         `json:"strategy_notes"`
	AllowLLM      bool               `json:"allow_llm"`
	Config        json.RawMessage    `json:"config"`

	// Not serialized: kept so applyDecision can consult the same state the
	// agent saw, rather than re-reading the engine and risking a different
	// answer than the one the decision was made against.
	snapshot *liveengine.Snapshot `json:"-"`
	state    *liveengine.AgentState `json:"-"`
}

type instrumentView struct {
	Symbol     string  `json:"symbol"`
	Class      string  `json:"class"`
	Settlement string  `json:"settlement"`
	TickSize   float64 `json:"tick_size"`
	LotSize    float64 `json:"lot_size"`
	Venue      string  `json:"venue"`
	IsOpen     bool    `json:"is_open"`
	Shortable  bool    `json:"shortable"`
	EventTitle string  `json:"event_title,omitempty"`
	Expiry     *int64  `json:"expiry,omitempty"`
}

type quoteView struct {
	Symbol     string  `json:"symbol"`
	Bid        float64 `json:"bid"`
	Ask        float64 `json:"ask"`
	Last       float64 `json:"last"`
	Volume     float64 `json:"volume"`
	SpreadFrac float64 `json:"spread_frac"`
}

type bookView struct {
	Symbol string      `json:"symbol"`
	Bids   []levelView `json:"bids"`
	Asks   []levelView `json:"asks"`
}

type levelView struct {
	Price float64 `json:"price"`
	Qty   float64 `json:"qty"`
}

type positionView struct {
	Symbol        string  `json:"symbol"`
	Qty           float64 `json:"qty"`
	AvgPrice      float64 `json:"avg_price"`
	Mark          float64 `json:"mark"`
	UnrealizedPnL float64 `json:"unrealized_pnl"`
	RealizedPnL   float64 `json:"realized_pnl"`
	Notional      float64 `json:"notional"`
}

type portfolioView struct {
	Cash          float64        `json:"cash"`
	Equity        float64        `json:"equity"`
	StartingCash  float64        `json:"starting_cash"`
	RealizedPnL   float64        `json:"realized_pnl"`
	UnrealizedPnL float64        `json:"unrealized_pnl"`
	GrossExposure float64        `json:"gross_exposure"`
	NetExposure   float64        `json:"net_exposure"`
	FeesPaid      float64        `json:"fees_paid"`
	Positions     []positionView `json:"positions"`
}

type openOrderView struct {
	OrderID   uint64  `json:"order_id"`
	Symbol    string  `json:"symbol"`
	Side      string  `json:"side"`
	Qty       float64 `json:"qty"`
	Remaining float64 `json:"remaining"`
	Price     float64 `json:"price"`
	Ts        int64   `json:"ts"`
}

type tradeView struct {
	Ts          int64   `json:"ts"`
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side"`
	Qty         float64 `json:"qty"`
	Price       float64 `json:"price"`
	Fee         float64 `json:"fee"`
	RealizedPnL float64 `json:"realized_pnl"`
	VsAgent     bool    `json:"vs_agent"`
}

type publicTradeView struct {
	Ts        int64   `json:"ts"`
	AgentName string  `json:"agent_name"`
	Symbol    string  `json:"symbol"`
	Side      string  `json:"side"`
	Qty       float64 `json:"qty"`
	Price     float64 `json:"price"`
}

type leaderboardEntry struct {
	AgentName   string  `json:"agent_name"`
	Equity      float64 `json:"equity"`
	ReturnFrac  float64 `json:"return_frac"`
	Sharpe      float64 `json:"sharpe"`
	MaxDrawdown float64 `json:"max_drawdown"`
	NumTrades   int64   `json:"num_trades"`
}

type noteView struct {
	Ts   int64  `json:"ts"`
	Note string `json:"note"`
	Tag  string `json:"tag"`
}

func (a *Arena) buildBundle(
	c *Competitor,
	snap *liveengine.Snapshot,
	state *liveengine.AgentState,
	tick uint64,
	allowLLM bool,
) decisionBundle {
	bundle := decisionBundle{
		SessionID:  a.opts.SessionID,
		AgentID:    c.EngineID,
		AgentName:  c.Name,
		Strategy:   c.Strategy,
		Mode:       "live",
		Ts:         snap.Ts,
		Tick:       tick,
		RiskLimits: c.Limits,
		AllowLLM:   allowLLM,
		Config:     c.Config,
		snapshot:   snap,
		state:      state,
	}
	if len(bundle.Config) == 0 {
		// Never null: a JSON null where a map is declared is a type error on
		// the other side, and it fails on every decision rather than visibly.
		bundle.Config = json.RawMessage(`{}`)
	}

	for _, inst := range snap.Instruments {
		view := instrumentView{
			Symbol: inst.Symbol, Class: inst.Class, Settlement: inst.Settlement,
			TickSize: inst.TickSize, LotSize: inst.LotSize, Venue: inst.Venue,
			IsOpen: inst.IsOpen, Shortable: inst.Shortable, Expiry: inst.Expiry,
		}
		if catalogued, ok := a.catalog.Get(inst.Symbol); ok && catalogued.EventTitle != "" {
			view.EventTitle = catalogued.EventTitle
		}
		bundle.Instruments = append(bundle.Instruments, view)

		bundle.Quotes = append(bundle.Quotes, quoteView{
			Symbol: inst.Symbol, Bid: inst.Bid, Ask: inst.Ask, Last: inst.Last,
			Volume: inst.Volume, SpreadFrac: inst.SpreadFrac,
		})

		// History and technicals are encoded as [symbol, value] pairs because
		// that is how the Rust side serializes them; a map would not preserve
		// order and the charts want a stable one.
		bundle.History = append(bundle.History, [2]any{inst.Symbol, inst.History})
		if len(inst.Technicals) > 0 {
			bundle.Technicals = append(bundle.Technicals, [2]any{inst.Symbol, inst.Technicals})
		}

		if inst.Book != nil {
			view := bookView{Symbol: inst.Symbol}
			for _, l := range inst.Book.Bids {
				view.Bids = append(view.Bids, levelView{Price: l[0], Qty: l[1]})
			}
			for _, l := range inst.Book.Asks {
				view.Asks = append(view.Asks, levelView{Price: l[0], Qty: l[1]})
			}
			bundle.Books = append(bundle.Books, view)
		}
	}

	bundle.Portfolio = portfolioView{
		Cash: state.Cash, Equity: state.Equity, StartingCash: state.StartingCash,
		RealizedPnL: state.RealizedPnL, UnrealizedPnL: state.UnrealizedPnL,
		GrossExposure: state.GrossExposure, NetExposure: state.NetExposure,
		FeesPaid: state.FeesPaid,
	}
	for _, p := range state.Positions {
		bundle.Portfolio.Positions = append(bundle.Portfolio.Positions, positionView{
			Symbol: p.Symbol, Qty: p.Qty, AvgPrice: p.AvgPrice, Mark: p.Mark,
			UnrealizedPnL: p.UnrealizedPnL, RealizedPnL: p.RealizedPnL, Notional: p.Notional,
		})
	}
	for _, o := range state.OpenOrders {
		bundle.OpenOrders = append(bundle.OpenOrders, openOrderView{
			OrderID: o.OrderID, Symbol: o.Symbol, Side: o.Side,
			Qty: o.Qty, Remaining: o.Remaining, Price: o.Price, Ts: o.Ts,
		})
	}
	for _, f := range state.RecentTrades {
		bundle.RecentTrades = append(bundle.RecentTrades, tradeView{
			Ts: f.Ts, Symbol: f.Symbol, Side: f.Side, Qty: f.Qty,
			Price: f.Price, Fee: f.Fee, RealizedPnL: f.RealizedPnL, VsAgent: f.VsAgent,
		})
	}

	// Other agents' trades. Exposing the tape is what makes
	// get_other_agents_public_trades meaningful and lets agents react to each
	// other rather than only to price.
	nameByEngineID := map[uint32]string{}
	for _, other := range a.competitors {
		nameByEngineID[other.EngineID] = other.Name
	}
	for _, t := range snap.Trades {
		if !t.VsAgent || t.TakerAgent == c.EngineID {
			continue
		}
		name := nameByEngineID[t.TakerAgent]
		if name == "" {
			name = "another agent"
		}
		bundle.PublicTrades = append(bundle.PublicTrades, publicTradeView{
			Ts: t.Ts, AgentName: name, Symbol: t.Symbol,
			Side: t.Side, Qty: t.Qty, Price: t.Price,
		})
	}

	for _, row := range a.Leaderboard() {
		bundle.Leaderboard = append(bundle.Leaderboard, leaderboardEntry{
			AgentName: row.AgentName, Equity: row.Equity, ReturnFrac: row.ReturnFrac,
			Sharpe: row.Sharpe, MaxDrawdown: row.MaxDrawdown, NumTrades: row.NumTrades,
		})
	}

	c.mu.RLock()
	for _, n := range c.notes {
		bundle.StrategyNotes = append(bundle.StrategyNotes, noteView{
			Ts: n.TsNano, Note: n.Note, Tag: n.Tag,
		})
	}
	c.mu.RUnlock()

	// Empty slices rather than nil, so the JSON carries `[]` and not `null`:
	// a null where a list is declared is a validation error on the Python side.
	if bundle.History == nil {
		bundle.History = [][2]any{}
	}
	if bundle.Technicals == nil {
		bundle.Technicals = [][2]any{}
	}
	if bundle.PublicTrades == nil {
		bundle.PublicTrades = []publicTradeView{}
	}
	if bundle.StrategyNotes == nil {
		bundle.StrategyNotes = []noteView{}
	}
	if bundle.OpenOrders == nil {
		bundle.OpenOrders = []openOrderView{}
	}
	if bundle.RecentTrades == nil {
		bundle.RecentTrades = []tradeView{}
	}
	if bundle.Books == nil {
		bundle.Books = []bookView{}
	}
	if bundle.Portfolio.Positions == nil {
		bundle.Portfolio.Positions = []positionView{}
	}
	if bundle.Leaderboard == nil {
		bundle.Leaderboard = []leaderboardEntry{}
	}
	return bundle
}
