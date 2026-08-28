// Package model holds the platform's domain types.
//
// These mirror the wire types the Rust engine and the Python agents use. They
// are hand-written on all three sides and validated against the shared fixtures
// in schemas/fixtures/ — see internal/risk for the same pattern applied to the
// risk rules.
package model

import (
	"encoding/json"
	"time"
)

// AssetClass and Settlement are the two properties that let one code path serve
// crypto, equities and event contracts. Nothing downstream branches on the
// asset class by name; it branches on whether the thing settles continuously or
// to a binary outcome, and on whether it has a trading calendar.
type AssetClass string

const (
	ClassCrypto AssetClass = "crypto"
	ClassEquity AssetClass = "equity"
	ClassEvent  AssetClass = "event"
	ClassFuture AssetClass = "future"
)

type Settlement string

const (
	SettlementContinuous Settlement = "continuous"
	SettlementBinary     Settlement = "binary"
)

type Instrument struct {
	Symbol     string     `json:"symbol"`
	Class      AssetClass `json:"class"`
	Settlement Settlement `json:"settlement"`
	Venue      string     `json:"venue"`
	TickSize   float64    `json:"tick_size"`
	LotSize    float64    `json:"lot_size"`
	QuoteCcy   string     `json:"quote_currency"`
	// Calendar key; empty means the instrument trades continuously.
	CalendarID string `json:"calendar_id,omitempty"`
	// Nanoseconds since epoch, for event contracts and futures.
	Expiry     int64  `json:"expiry,omitempty"`
	EventTitle string `json:"event_title,omitempty"`
	Shortable  bool   `json:"shortable"`
	// Where this instrument's prices come from, e.g. "coinbase", "kalshi".
	Source string `json:"source,omitempty"`
}

func (i Instrument) IsBinary() bool { return i.Settlement == SettlementBinary }

// Tick is the normalized market update. Every data adapter — Coinbase, Yahoo,
// Stooq, Kalshi — produces this and nothing else, which is what stops
// asset-specific handling leaking into the arena.
type Tick struct {
	Symbol string  `json:"symbol"`
	TsNano int64   `json:"ts"`
	Bid    float64 `json:"bid"`
	Ask    float64 `json:"ask"`
	Last   float64 `json:"last"`
	// Volume over the interval this tick represents.
	Volume float64 `json:"volume"`
	Open   bool    `json:"is_open"`
}

func (t Tick) Mid() float64 {
	if t.Bid > 0 && t.Ask > 0 {
		return (t.Bid + t.Ask) / 2
	}
	return t.Last
}

func (t Tick) SpreadFrac() float64 {
	mid := t.Mid()
	if mid <= 0 || t.Bid <= 0 || t.Ask <= 0 {
		return 0
	}
	return (t.Ask - t.Bid) / mid
}

// AgentKind distinguishes how an agent's decisions are produced.
type AgentKind string

const (
	// Runs inside our own LangGraph harness. The reference agents and
	// bring-your-own-prompt submissions are both this.
	KindHosted AgentKind = "hosted"
	// A URL we POST market state to and read a decision back from.
	KindWebhook AgentKind = "webhook"
	// Python written on the site — by the model from a description, or by hand
	// in the editor. The code is ours to run, in a sandbox, and is versioned.
	KindAuthored AgentKind = "authored"
)

// AgentVersion is one saved revision of an authored agent's code.
//
// Code is stored whole. These are a few kilobytes each, and someone rolling
// back a bad edit wants the file that worked rather than a reconstruction of
// it.
type AgentVersion struct {
	ID      int64  `json:"id"`
	AgentID int64  `json:"agent_id"`
	Version int    `json:"version"`
	Code    string `json:"code"`
	// What the author asked for, when the model wrote it. Empty for hand edits.
	Description string `json:"description,omitempty"`
	// One line lifted from the module docstring, for the version list.
	Summary string `json:"summary,omitempty"`
	// The node and edge structure at the time of saving, so the history can be
	// drawn without re-running anything.
	Graph     json.RawMessage `json:"graph,omitempty"`
	IsCurrent bool            `json:"is_current"`
	CreatedAt time.Time       `json:"created_at"`
}

type AgentStatus string

const (
	StatusActive       AgentStatus = "active"
	StatusHalted       AgentStatus = "halted"
	StatusDisqualified AgentStatus = "disqualified"
)

type Agent struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Kind     AgentKind `json:"kind"`
	Strategy string    `json:"strategy"`
	// Owner-supplied configuration: personality prompt, model, thresholds.
	Config json.RawMessage `json:"config"`
	// For webhook agents.
	WebhookURL string `json:"webhook_url,omitempty"`
	// Hash of the owner's API key. The key itself is shown once at creation and
	// never stored.
	OwnerKeyHash string `json:"-"`
	OwnerLabel   string `json:"owner_label,omitempty"`
	// The account that created this agent. Zero for agents registered by API
	// key alone, which is still supported for webhook owners.
	OwnerUserID int64       `json:"owner_user_id,omitempty"`
	Status      AgentStatus `json:"status"`
	CreatedAt   time.Time   `json:"created_at"`
}

type SessionKind string

const (
	SessionBacktest SessionKind = "backtest"
	SessionLive     SessionKind = "live"
)

type SessionStatus string

const (
	SessionQueued  SessionStatus = "queued"
	SessionRunning SessionStatus = "running"
	SessionDone    SessionStatus = "done"
	SessionFailed  SessionStatus = "failed"
)

type Session struct {
	ID           string        `json:"id"`
	Kind         SessionKind   `json:"kind"`
	Status       SessionStatus `json:"status"`
	Symbols      []string      `json:"symbols"`
	StartingCash float64       `json:"starting_cash"`
	CreatedAt    time.Time     `json:"created_at"`
	StartedAt    *time.Time    `json:"started_at,omitempty"`
	EndedAt      *time.Time    `json:"ended_at,omitempty"`
	Error        string        `json:"error,omitempty"`
	// Progress in [0,1] for a running backtest.
	Progress float64 `json:"progress"`
	// The job description for a backtest, or the arena config for a live session.
	Config json.RawMessage `json:"config,omitempty"`
	// The full BacktestResult, once complete.
	Result json.RawMessage `json:"result,omitempty"`
	// Whose run this is, for counting against a plan. Zero for the live arena
	// and for anything queued before accounts existed.
	OwnerUserID int64 `json:"-"`
}

// Fill is one execution, from one agent's point of view.
type Fill struct {
	ID          int64   `json:"id"`
	SessionID   string  `json:"session_id"`
	AgentID     int64   `json:"agent_id"`
	TsNano      int64   `json:"ts"`
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side"`
	Qty         float64 `json:"qty"`
	Price       float64 `json:"price"`
	Fee         float64 `json:"fee"`
	RealizedPnL float64 `json:"realized_pnl"`
	// True when the counterparty was another competing agent.
	VsAgent bool `json:"vs_agent"`
}

// EquityPoint samples an agent's account value.
type EquityPoint struct {
	SessionID     string  `json:"session_id"`
	AgentID       int64   `json:"agent_id"`
	TsNano        int64   `json:"ts"`
	Equity        float64 `json:"equity"`
	Cash          float64 `json:"cash"`
	GrossExposure float64 `json:"gross_exposure"`
	Drawdown      float64 `json:"drawdown"`
}

// ReasoningEvent is one entry in the live reasoning feed.
type ReasoningEvent struct {
	ID          int64           `json:"id"`
	SessionID   string          `json:"session_id"`
	AgentID     int64           `json:"agent_id"`
	AgentName   string          `json:"agent_name"`
	TsNano      int64           `json:"ts"`
	Tick        uint64          `json:"tick"`
	Thesis      string          `json:"thesis"`
	Explanation string          `json:"explanation"`
	Confidence  float64         `json:"confidence"`
	Signals     json.RawMessage `json:"signals,omitempty"`
	DecidedBy   string          `json:"decided_by"`
	UsedLLM     bool            `json:"used_llm"`
	Model       string          `json:"model,omitempty"`
	LatencyMs   float64         `json:"latency_ms"`
	Actions     []string        `json:"actions"`
	// What the risk gate refused, and why. Shown in the same feed as the
	// reasoning so server-side enforcement is legible rather than invisible.
	Rejections []string `json:"rejections"`
}

// Position as the API reports it.
type Position struct {
	Symbol        string  `json:"symbol"`
	Qty           float64 `json:"qty"`
	AvgPrice      float64 `json:"avg_price"`
	Mark          float64 `json:"mark"`
	UnrealizedPnL float64 `json:"unrealized_pnl"`
	RealizedPnL   float64 `json:"realized_pnl"`
	Notional      float64 `json:"notional"`
}

// LeaderboardRow is one agent's standing in a session.
type LeaderboardRow struct {
	AgentID     int64   `json:"agent_id"`
	AgentName   string  `json:"agent_name"`
	Strategy    string  `json:"strategy"`
	Equity      float64 `json:"equity"`
	ReturnFrac  float64 `json:"return_frac"`
	RealizedPnL float64 `json:"realized_pnl"`
	Sharpe      float64 `json:"sharpe"`
	MaxDrawdown float64 `json:"max_drawdown"`
	NumTrades   int64   `json:"num_trades"`
	// Fills against another agent rather than seeded liquidity.
	AgentVsAgent int64       `json:"agent_vs_agent"`
	Status       AgentStatus `json:"status"`
	Rank         int         `json:"rank"`
}

// StrategyNote is an agent's memory of an earlier trade.
type StrategyNote struct {
	SessionID string `json:"session_id"`
	AgentID   int64  `json:"agent_id"`
	TsNano    int64  `json:"ts"`
	Note      string `json:"note"`
	Tag       string `json:"tag"`
}

// NowNano is the platform's clock. Everything timestamps in nanoseconds since
// epoch to match the engine, which has no other notion of time.
func NowNano() int64 { return time.Now().UnixNano() }

// --- accounts ---------------------------------------------------------------
//
// Named User and LoginSession rather than Session, because Session above is
// already a *trading* session. Two things called Session in one package is how
// you end up passing the wrong one to a function that accepts both.

type User struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
	// A short display name derived from the email, so a leaderboard shows
	// "sanika" rather than a full address. People do not expect their email
	// address on a public board.
	Handle    string    `json:"handle"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`

	// What this account has paid for. "free" for everybody who has not.
	Tier string `json:"tier"`
	// Stripe's identifier for this person. Empty until they first check out,
	// and kept afterwards even if they cancel — it is how a returning customer
	// resumes rather than becoming a second customer with a second card.
	StripeCustomerID string `json:"-"`
	// Stripe's word for the subscription: active, past_due, canceled and so
	// on. Stored rather than inferred so support questions have an answer.
	SubscriptionStatus string `json:"subscription_status,omitempty"`
	// When the paid period ends. A cancelled subscription keeps its tier until
	// this passes: somebody who paid for the month gets the month.
	SubscriptionEnds time.Time `json:"subscription_ends,omitempty"`
}

// LoginSession is a browser session, created after a magic link is used.
type LoginSession struct {
	// The opaque cookie value is never stored; only its hash.
	TokenHash string    `json:"-"`
	UserID    int64     `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// MagicLink is a single-use email login token.
type MagicLink struct {
	TokenHash string
	Email     string
	CreatedAt time.Time
	ExpiresAt time.Time
	// Set when redeemed, so a link cannot be replayed out of someone's inbox.
	UsedAt *time.Time
}

// ModelKey is a user's API key for one model provider, held encrypted.
//
// Ciphertext is json:"-" so that no handler can return it by accident — the
// safest way to keep a secret out of a response is for the type not to be able
// to carry it there.
type ModelKey struct {
	ID       int64  `json:"id"`
	UserID   int64  `json:"-"`
	Provider string `json:"provider"`
	// Encrypted with the platform's master secret. Never leaves the server.
	Ciphertext string `json:"-"`
	// A stable, non-reversible identifier, so the UI can say "still the same
	// key" without the key.
	Fingerprint string `json:"fingerprint"`
	// The last four characters, for recognising it in a list.
	Hint string `json:"hint"`
	// For OpenAI-compatible providers.
	BaseURL   string    `json:"base_url,omitempty"`
	Model     string    `json:"model,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// LadderEntry is one row of a market's ladder.
type LadderEntry struct {
	Rank       int     `json:"rank"`
	AgentID    int64   `json:"agent_id"`
	AgentName  string  `json:"agent_name"`
	Kind       string  `json:"kind"`
	OwnerLabel string  `json:"owner_label,omitempty"`
	Market     string  `json:"market"`
	Rating     float64 `json:"rating"`
	// A word for the number, because "1240" means nothing on its own.
	Tier   string `json:"tier"`
	Games  int    `json:"games"`
	Wins   int    `json:"wins"`
	Losses int    `json:"losses"`
	Draws  int    `json:"draws"`
	// True for the example agents, whose ratings are pegged.
	Fixed bool `json:"fixed"`
}

// Duel is one head-to-head match.
type Duel struct {
	ID           string `json:"id"`
	Market       string `json:"market"`
	Seed         int64  `json:"seed"`
	ChallengerID int64  `json:"challenger_id"`
	OpponentID   int64  `json:"opponent_id"`
	// Whether the two shared an order book and could fill each other.
	Interference bool `json:"interference"`
	// Which pool the duel's twenty-five names were drawn from. Empty means the
	// whole market for the class.
	Sector string `json:"sector,omitempty"`
	Status string `json:"status"`
	// "challenger_wins", "opponent_wins" or "draw".
	Outcome string  `json:"outcome,omitempty"`
	Margin  float64 `json:"margin"`
	FromTs  int64   `json:"from_ts"`
	ToTs    int64   `json:"to_ts"`
	Error   string  `json:"error,omitempty"`

	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// DuelOutcome is the summary written back when a duel finishes.
type DuelOutcome struct {
	Outcome string
	Margin  float64
	FromTs  int64
	ToTs    int64
}

// LiveRunStatus is where a live run has got to.
type LiveRunStatus string

const (
	LiveRunning LiveRunStatus = "running"
	// Stopped by its owner.
	LiveStopped LiveRunStatus = "stopped"
	// Reached the seven-day limit on its own.
	LiveExpired LiveRunStatus = "expired"
	// Died. The reason is on the record.
	LiveFailed LiveRunStatus = "failed"
)

// LiveRun is one person's agent trading real prices with paper money.
//
// Bounded on purpose. A live run costs a machine doing work continuously —
// a sandboxed decision every tick, for days — so it has an owner, an expiry,
// and a tick rate the owner chose to match what their strategy actually needs.
type LiveRun struct {
	ID           string   `json:"id"`
	OwnerUserID  int64    `json:"-"`
	AgentID      int64    `json:"agent_id"`
	AgentName    string   `json:"agent_name"`
	Symbols      []string `json:"symbols"`
	StartingCash float64  `json:"starting_cash"`
	// How long between decisions.
	TickSeconds int           `json:"tick_seconds"`
	Status      LiveRunStatus `json:"status"`
	// Whether it appears on the public arena alongside the built-in agents.
	// Off by default: a losing agent is nobody else's business unless its
	// owner says so.
	Public    bool       `json:"public"`
	Error     string     `json:"error,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	StoppedAt *time.Time `json:"stopped_at,omitempty"`
}
