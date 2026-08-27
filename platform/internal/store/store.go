// Package store persists everything the platform needs to survive a restart.
//
// The Store interface is what the rest of the platform depends on; the SQLite
// implementation is what runs locally. SQLite is a deliberate choice for this
// stage: pure Go (no cgo), no daemon, no Docker, and it holds a session's worth
// of ticks and fills without complaint. The interface exists so a Postgres
// implementation can be selected by DSN scheme when this moves to Cloud SQL,
// without the arena or the API knowing.
package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/pronton1234/agent-trading-arena/platform/internal/elo"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

var ErrNotFound = errors.New("not found")

type Store interface {
	// Live runs: one person's agent trading real prices with paper money.
	CreateLiveRun(ctx context.Context, r *model.LiveRun) error
	GetLiveRun(ctx context.Context, id string) (*model.LiveRun, error)
	ListLiveRunsForUser(ctx context.Context, userID int64, limit int) ([]model.LiveRun, error)
	ListPublicLiveRuns(ctx context.Context, limit int) ([]model.LiveRun, error)
	ListRunningLiveRuns(ctx context.Context) ([]model.LiveRun, error)
	CountRunningLiveRunsForUser(ctx context.Context, userID int64) (int, error)
	FinishLiveRun(ctx context.Context, id string, status model.LiveRunStatus, reason string) error
	SetLiveRunPublic(ctx context.Context, id string, public bool) error

	// Accounts
	UpsertUserByEmail(ctx context.Context, email string) (*model.User, error)
	GetUser(ctx context.Context, id int64) (*model.User, error)
	CreateMagicLink(ctx context.Context, link model.MagicLink) error
	// RedeemMagicLink consumes a link atomically and returns the email it was
	// issued for. Atomicity is the whole point: a link forwarded or leaked from
	// an inbox must work exactly once.
	RedeemMagicLink(ctx context.Context, tokenHash string) (string, error)
	CreateLoginSession(ctx context.Context, s model.LoginSession) error
	UserBySessionToken(ctx context.Context, tokenHash string) (*model.User, error)
	DeleteLoginSession(ctx context.Context, tokenHash string) error

	// Agents
	CreateAgent(ctx context.Context, a *model.Agent) error
	ListAgentsForUser(ctx context.Context, userID int64) ([]model.Agent, error)
	GetAgent(ctx context.Context, id int64) (*model.Agent, error)
	GetAgentByName(ctx context.Context, name string) (*model.Agent, error)
	ListAgents(ctx context.Context) ([]model.Agent, error)
	UpdateAgentStatus(ctx context.Context, id int64, status model.AgentStatus) error
	UpdateAgentConfig(ctx context.Context, id int64, config json.RawMessage) error
	// AgentByKeyHash resolves an API key to its owner's agent, for authenticated
	// routes. Returns ErrNotFound rather than a nil agent so a caller cannot
	// forget to check.
	AgentByKeyHash(ctx context.Context, hash string) (*model.Agent, error)

	// Authored agents: every save of the code, so a bad edit can be undone.
	SaveAgentVersion(ctx context.Context, v *model.AgentVersion) error
	CurrentAgentVersion(ctx context.Context, agentID int64) (*model.AgentVersion, error)
	GetAgentVersion(ctx context.Context, agentID int64, version int) (*model.AgentVersion, error)
	ListAgentVersions(ctx context.Context, agentID int64) ([]model.AgentVersion, error)
	RestoreAgentVersion(ctx context.Context, agentID int64, version int) (*model.AgentVersion, error)

	// Model provider keys, held encrypted. Nothing in this layer can produce a
	// plaintext key, which is deliberate.
	PutModelKey(ctx context.Context, k model.ModelKey) error
	ListModelKeys(ctx context.Context, userID int64) ([]model.ModelKey, error)
	DeleteModelKey(ctx context.Context, userID int64, provider string) error
	ModelKeyForAgent(ctx context.Context, agentID int64) (provider, ciphertext, baseURL, model string, err error)

	// The ladder.
	Rating(ctx context.Context, agentID int64, market elo.Market) (elo.Rating, error)
	PutRating(ctx context.Context, r elo.Rating) error
	Leaderboard(ctx context.Context, market elo.Market, limit int) ([]model.LadderEntry, error)
	RatedOpponents(ctx context.Context, market elo.Market, exclude int64, rating float64) ([]model.LadderEntry, error)

	CreateDuel(ctx context.Context, d *model.Duel) error
	FinishDuel(ctx context.Context, id string, outcome model.DuelOutcome, result json.RawMessage) error
	FailDuel(ctx context.Context, id, reason string) error
	GetDuel(ctx context.Context, id string) (*model.Duel, error)
	DuelReplay(ctx context.Context, id string) (json.RawMessage, error)
	ListDuels(ctx context.Context, agentID int64, limit int) ([]model.Duel, error)

	// Sessions
	CreateSession(ctx context.Context, s *model.Session) error
	GetSession(ctx context.Context, id string) (*model.Session, error)
	ListSessions(ctx context.Context, kind model.SessionKind, limit int) ([]model.Session, error)
	UpdateSession(ctx context.Context, s *model.Session) error
	// ClaimQueuedSession atomically moves one queued session to running and
	// returns it. Returns ErrNotFound when the queue is empty. Atomicity is what
	// lets several workers share one queue without a lock in the caller.
	ClaimQueuedSession(ctx context.Context, kind model.SessionKind) (*model.Session, error)

	// Session data
	AppendFills(ctx context.Context, fills []model.Fill) error
	ListFills(ctx context.Context, sessionID string, agentID int64, limit int) ([]model.Fill, error)
	AppendEquity(ctx context.Context, points []model.EquityPoint) error
	ListEquity(ctx context.Context, sessionID string, agentID int64) ([]model.EquityPoint, error)
	AppendReasoning(ctx context.Context, events []model.ReasoningEvent) error
	ListReasoning(ctx context.Context, sessionID string, limit int) ([]model.ReasoningEvent, error)

	// Agent memory, which is what makes agents adapt across a session.
	AppendNote(ctx context.Context, n model.StrategyNote) error
	ListNotes(ctx context.Context, sessionID string, agentID int64, limit int) ([]model.StrategyNote, error)

	// Instruments
	UpsertInstrument(ctx context.Context, i model.Instrument) error
	ListInstruments(ctx context.Context) ([]model.Instrument, error)

	// Event log — every inbound event in a live session, append-only. Arena
	// state is rebuildable by replaying it, which gives crash recovery and a
	// "replay this session" view for free.
	AppendEvent(ctx context.Context, sessionID string, tsNano int64, kind string, payload json.RawMessage) error
	ListEvents(ctx context.Context, sessionID string, afterID int64, limit int) ([]Event, error)

	Close() error
}

type Event struct {
	ID        int64           `json:"id"`
	SessionID string          `json:"session_id"`
	TsNano    int64           `json:"ts"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
}
