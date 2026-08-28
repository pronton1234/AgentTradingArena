package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

type SQLite struct {
	db *sql.DB
}

// Open opens (and migrates) a SQLite database.
//
// The pragmas matter more than they look. WAL lets the arena write ticks while
// the API reads them, which is the whole access pattern here. busy_timeout
// turns the "database is locked" error — the classic way a SQLite service falls
// over under concurrency — into a short wait.
func Open(path string) (*SQLite, error) {
	dsn := fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)",
		path,
	)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	// A single writer avoids lock contention entirely; reads still go through
	// WAL concurrently.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &SQLite{db: db}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  email      TEXT NOT NULL UNIQUE,
  handle     TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  last_seen  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS magic_links (
  token_hash TEXT PRIMARY KEY,
  email      TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  used_at    INTEGER
);
CREATE INDEX IF NOT EXISTS idx_magic_expiry ON magic_links(expires_at);

CREATE TABLE IF NOT EXISTS login_sessions (
  token_hash TEXT PRIMARY KEY,
  user_id    INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_login_expiry ON login_sessions(expires_at);

CREATE TABLE IF NOT EXISTS agents (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  name          TEXT NOT NULL UNIQUE,
  kind          TEXT NOT NULL,
  strategy      TEXT NOT NULL,
  config        TEXT NOT NULL DEFAULT '{}',
  webhook_url   TEXT NOT NULL DEFAULT '',
  owner_key_hash TEXT NOT NULL DEFAULT '',
  owner_label   TEXT NOT NULL DEFAULT '',
  owner_user_id INTEGER NOT NULL DEFAULT 0,
  status        TEXT NOT NULL DEFAULT 'active',
  created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agents_key ON agents(owner_key_hash);

CREATE TABLE IF NOT EXISTS sessions (
  id            TEXT PRIMARY KEY,
  kind          TEXT NOT NULL,
  status        TEXT NOT NULL,
  symbols       TEXT NOT NULL DEFAULT '[]',
  starting_cash REAL NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL,
  started_at    INTEGER,
  ended_at      INTEGER,
  error         TEXT NOT NULL DEFAULT '',
  progress      REAL NOT NULL DEFAULT 0,
  config        TEXT,
  result        TEXT
);
CREATE INDEX IF NOT EXISTS idx_sessions_queue ON sessions(kind, status, created_at);

CREATE TABLE IF NOT EXISTS live_runs (
  id            TEXT PRIMARY KEY,
  owner_user_id INTEGER NOT NULL,
  agent_id      INTEGER NOT NULL,
  agent_name    TEXT NOT NULL DEFAULT '',
  symbols       TEXT NOT NULL DEFAULT '[]',
  starting_cash REAL NOT NULL,
  tick_seconds  INTEGER NOT NULL,
  status        TEXT NOT NULL,
  public        INTEGER NOT NULL DEFAULT 0,
  error         TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL,
  expires_at    INTEGER NOT NULL,
  stopped_at    INTEGER
);
CREATE INDEX IF NOT EXISTS idx_live_owner ON live_runs(owner_user_id, status);
CREATE INDEX IF NOT EXISTS idx_live_status ON live_runs(status, expires_at);

CREATE TABLE IF NOT EXISTS fills (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id   TEXT NOT NULL,
  agent_id     INTEGER NOT NULL,
  ts           INTEGER NOT NULL,
  symbol       TEXT NOT NULL,
  side         TEXT NOT NULL,
  qty          REAL NOT NULL,
  price        REAL NOT NULL,
  fee          REAL NOT NULL DEFAULT 0,
  realized_pnl REAL NOT NULL DEFAULT 0,
  vs_agent     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_fills_session ON fills(session_id, agent_id, ts);

CREATE TABLE IF NOT EXISTS equity_points (
  session_id     TEXT NOT NULL,
  agent_id       INTEGER NOT NULL,
  ts             INTEGER NOT NULL,
  equity         REAL NOT NULL,
  cash           REAL NOT NULL,
  gross_exposure REAL NOT NULL DEFAULT 0,
  drawdown       REAL NOT NULL DEFAULT 0,
  PRIMARY KEY (session_id, agent_id, ts)
);

CREATE TABLE IF NOT EXISTS reasoning (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id  TEXT NOT NULL,
  agent_id    INTEGER NOT NULL,
  agent_name  TEXT NOT NULL,
  ts          INTEGER NOT NULL,
  tick        INTEGER NOT NULL DEFAULT 0,
  thesis      TEXT NOT NULL DEFAULT '',
  explanation TEXT NOT NULL DEFAULT '',
  confidence  REAL NOT NULL DEFAULT 0,
  signals     TEXT NOT NULL DEFAULT '{}',
  decided_by  TEXT NOT NULL DEFAULT '',
  used_llm    INTEGER NOT NULL DEFAULT 0,
  model       TEXT NOT NULL DEFAULT '',
  latency_ms  REAL NOT NULL DEFAULT 0,
  actions     TEXT NOT NULL DEFAULT '[]',
  rejections  TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS idx_reasoning_session ON reasoning(session_id, id);

CREATE TABLE IF NOT EXISTS strategy_notes (
  session_id TEXT NOT NULL,
  agent_id   INTEGER NOT NULL,
  ts         INTEGER NOT NULL,
  note       TEXT NOT NULL,
  tag        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_notes ON strategy_notes(session_id, agent_id, ts);

CREATE TABLE IF NOT EXISTS instruments (
  symbol      TEXT PRIMARY KEY,
  class       TEXT NOT NULL,
  settlement  TEXT NOT NULL,
  venue       TEXT NOT NULL DEFAULT '',
  tick_size   REAL NOT NULL DEFAULT 0.01,
  lot_size    REAL NOT NULL DEFAULT 0,
  quote_ccy   TEXT NOT NULL DEFAULT 'USD',
  calendar_id TEXT NOT NULL DEFAULT '',
  expiry      INTEGER NOT NULL DEFAULT 0,
  event_title TEXT NOT NULL DEFAULT '',
  shortable   INTEGER NOT NULL DEFAULT 1,
  source      TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS events (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL,
  ts         INTEGER NOT NULL,
  kind       TEXT NOT NULL,
  payload    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_events_session ON events(session_id, id);

-- Every save of an authored agent's code, oldest first.
--
-- Code is kept rather than diffed: these are small, and a user rolling back a
-- broken edit wants the file that worked, not a reconstruction of it. Exactly
-- one version per agent is current.
CREATE TABLE IF NOT EXISTS agent_versions (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  agent_id    INTEGER NOT NULL,
  version     INTEGER NOT NULL,
  code        TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  summary     TEXT NOT NULL DEFAULT '',
  graph       TEXT NOT NULL DEFAULT '{}',
  is_current  INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  UNIQUE(agent_id, version)
);
CREATE INDEX IF NOT EXISTS idx_versions_agent ON agent_versions(agent_id, version DESC);

-- A user's model provider key, encrypted.
--
-- The ciphertext is useless without the master secret, which lives in Secret
-- Manager and never on this disk. The fingerprint lets the UI say "still the
-- same key" and lets us notice a key shared between accounts, without either
-- requiring the plaintext. One key per provider per user.
CREATE TABLE IF NOT EXISTS model_keys (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id     INTEGER NOT NULL,
  provider    TEXT NOT NULL,
  ciphertext  TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  hint        TEXT NOT NULL DEFAULT '',
  base_url    TEXT NOT NULL DEFAULT '',
  model       TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  UNIQUE(user_id, provider)
);
CREATE INDEX IF NOT EXISTS idx_model_keys_user ON model_keys(user_id);

-- One agent's standing in one market. Crypto and equities only.
CREATE TABLE IF NOT EXISTS ratings (
  agent_id   INTEGER NOT NULL,
  market     TEXT NOT NULL,
  rating     REAL NOT NULL,
  games      INTEGER NOT NULL DEFAULT 0,
  wins       INTEGER NOT NULL DEFAULT 0,
  losses     INTEGER NOT NULL DEFAULT 0,
  draws      INTEGER NOT NULL DEFAULT 0,
  -- The example agents are pegged, so the ladder has stable rungs.
  fixed      INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (agent_id, market)
);
CREATE INDEX IF NOT EXISTS idx_ratings_board ON ratings(market, rating DESC);

-- One fought duel.
--
-- The full result is kept as JSON because the browser replays it bar by bar:
-- both equity curves, every fill and every line of reasoning. Splitting that
-- into columns would mean reassembling it on every view, and it is never
-- queried by its parts.
CREATE TABLE IF NOT EXISTS duels (
  id            TEXT PRIMARY KEY,
  market        TEXT NOT NULL,
  seed          INTEGER NOT NULL,
  challenger_id INTEGER NOT NULL,
  opponent_id   INTEGER NOT NULL,
  interference  INTEGER NOT NULL DEFAULT 1,
  status        TEXT NOT NULL DEFAULT 'queued',
  outcome       TEXT NOT NULL DEFAULT '',
  margin        REAL NOT NULL DEFAULT 0,
  from_ts       INTEGER NOT NULL DEFAULT 0,
  to_ts         INTEGER NOT NULL DEFAULT 0,
  error         TEXT NOT NULL DEFAULT '',
  result        TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL,
  finished_at   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_duels_recent ON duels(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_duels_challenger ON duels(challenger_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_duels_opponent ON duels(opponent_id, created_at DESC);
`

// addedColumns are columns introduced after a table first shipped.
//
// CREATE TABLE IF NOT EXISTS does nothing to a table that already exists, so a
// new column in `schema` above reaches a fresh database and silently misses
// every existing one — and the failure surfaces later as "no such column" from
// an index or a query, far from the change that caused it. These are applied
// explicitly.
var addedColumns = []struct{ table, column, definition string }{
	{"agents", "owner_user_id", "INTEGER NOT NULL DEFAULT 0"},
	// Billing. Everyone who already had an account keeps working: the default
	// is the free plan, and a free plan with no Stripe customer behind it is
	// exactly what a new account looks like anyway.
	{"users", "tier", "TEXT NOT NULL DEFAULT 'free'"},
	{"users", "stripe_customer_id", "TEXT NOT NULL DEFAULT ''"},
	{"users", "subscription_status", "TEXT NOT NULL DEFAULT ''"},
	{"users", "subscription_ends", "INTEGER NOT NULL DEFAULT 0"},
	// Who ran a backtest, so the monthly and lifetime caps can be counted.
	// Zero means "before this column existed, or nobody signed in", and those
	// runs are deliberately not charged to anybody.
	{"sessions", "owner_user_id", "INTEGER NOT NULL DEFAULT 0"},
	// Which pool a duel's universe was drawn from. Older duels were fought over
	// a single hard-coded symbol and have no sector, which is what empty means.
	{"duels", "sector", "TEXT NOT NULL DEFAULT ''"},
}

func (s *SQLite) migrate(ctx context.Context) error {
	// Tables and indexes first, minus anything that depends on a column the
	// existing database may not have yet.
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("applying schema: %w", err)
	}
	if err := s.addMissingColumns(ctx); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, lateIndexes); err != nil {
		return fmt.Errorf("applying indexes: %w", err)
	}
	return nil
}

// addMissingColumns brings an existing database up to the current shape.
//
// It asks the database what it actually has rather than trying an ALTER and
// swallowing the error, so a genuine failure is still a failure.
func (s *SQLite) addMissingColumns(ctx context.Context) error {
	for _, c := range addedColumns {
		has, err := s.hasColumn(ctx, c.table, c.column)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", c.table, c.column, c.definition)
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("adding %s.%s: %w", c.table, c.column, err)
		}
	}
	return nil
}

func (s *SQLite) hasColumn(ctx context.Context, table, column string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid        int
			name, kind string
			notNull    int
			dflt       sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &kind, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// lateIndexes reference columns that may have just been added, so they run
// after the migration step rather than inside `schema`.
const lateIndexes = `
CREATE INDEX IF NOT EXISTS idx_agents_owner ON agents(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_owner ON sessions(owner_user_id, kind, created_at);
CREATE INDEX IF NOT EXISTS idx_users_stripe ON users(stripe_customer_id);
`

func (s *SQLite) Close() error { return s.db.Close() }

// --- agents ----------------------------------------------------------------

func (s *SQLite) CreateAgent(ctx context.Context, a *model.Agent) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	if len(a.Config) == 0 {
		a.Config = json.RawMessage(`{}`)
	}
	if a.Status == "" {
		a.Status = model.StatusActive
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO agents (name, kind, strategy, config, webhook_url, owner_key_hash, owner_label, owner_user_id, status, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		a.Name, a.Kind, a.Strategy, string(a.Config), a.WebhookURL,
		a.OwnerKeyHash, a.OwnerLabel, a.OwnerUserID, a.Status, a.CreatedAt.UnixNano())
	if err != nil {
		return err
	}
	a.ID, err = res.LastInsertId()
	return err
}

func scanAgent(row interface{ Scan(...any) error }) (*model.Agent, error) {
	var a model.Agent
	var cfg string
	var created int64
	err := row.Scan(&a.ID, &a.Name, &a.Kind, &a.Strategy, &cfg, &a.WebhookURL,
		&a.OwnerKeyHash, &a.OwnerLabel, &a.OwnerUserID, &a.Status, &created)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.Config = json.RawMessage(cfg)
	a.CreatedAt = time.Unix(0, created)
	return &a, nil
}

const agentCols = `id, name, kind, strategy, config, webhook_url, owner_key_hash, owner_label, owner_user_id, status, created_at`

func (s *SQLite) GetAgent(ctx context.Context, id int64) (*model.Agent, error) {
	return scanAgent(s.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE id = ?`, id))
}

func (s *SQLite) GetAgentByName(ctx context.Context, name string) (*model.Agent, error) {
	return scanAgent(s.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE name = ?`, name))
}

func (s *SQLite) AgentByKeyHash(ctx context.Context, hash string) (*model.Agent, error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	return scanAgent(s.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE owner_key_hash = ?`, hash))
}

func (s *SQLite) ListAgents(ctx context.Context) ([]model.Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+agentCols+` FROM agents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *SQLite) UpdateAgentStatus(ctx context.Context, id int64, status model.AgentStatus) error {
	_, err := s.db.ExecContext(ctx, `UPDATE agents SET status = ? WHERE id = ?`, status, id)
	return err
}

func (s *SQLite) UpdateAgentConfig(ctx context.Context, id int64, config json.RawMessage) error {
	if len(config) == 0 {
		config = json.RawMessage(`{}`)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE agents SET config = ? WHERE id = ?`, string(config), id)
	return err
}

// --- sessions --------------------------------------------------------------

func (s *SQLite) CreateSession(ctx context.Context, sess *model.Session) error {
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = time.Now()
	}
	symbols, _ := json.Marshal(sess.Symbols)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, kind, status, symbols, starting_cash, created_at, config, owner_user_id)
		 VALUES (?,?,?,?,?,?,?,?)`,
		sess.ID, sess.Kind, sess.Status, string(symbols), sess.StartingCash,
		sess.CreatedAt.UnixNano(), nullableJSON(sess.Config), sess.OwnerUserID)
	return err
}

func scanSession(row interface{ Scan(...any) error }) (*model.Session, error) {
	var s model.Session
	var symbols string
	var created int64
	var started, ended sql.NullInt64
	var config, result sql.NullString
	err := row.Scan(&s.ID, &s.Kind, &s.Status, &symbols, &s.StartingCash,
		&created, &started, &ended, &s.Error, &s.Progress, &config, &result)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(symbols), &s.Symbols)
	s.CreatedAt = time.Unix(0, created)
	if started.Valid {
		t := time.Unix(0, started.Int64)
		s.StartedAt = &t
	}
	if ended.Valid {
		t := time.Unix(0, ended.Int64)
		s.EndedAt = &t
	}
	if config.Valid {
		s.Config = json.RawMessage(config.String)
	}
	if result.Valid {
		s.Result = json.RawMessage(result.String)
	}
	return &s, nil
}

const sessionCols = `id, kind, status, symbols, starting_cash, created_at, started_at, ended_at, error, progress, config, result`

func (s *SQLite) GetSession(ctx context.Context, id string) (*model.Session, error) {
	return scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id))
}

func (s *SQLite) ListSessions(ctx context.Context, kind model.SessionKind, limit int) ([]model.Session, error) {
	if limit <= 0 {
		limit = 50
	}
	// The result blob can be megabytes; a list view never needs it.
	cols := strings.Replace(sessionCols, ", result", ", NULL as result", 1)
	q := `SELECT ` + cols + ` FROM sessions`
	args := []any{}
	if kind != "" {
		q += ` WHERE kind = ?`
		args = append(args, kind)
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sess)
	}
	return out, rows.Err()
}

func (s *SQLite) UpdateSession(ctx context.Context, sess *model.Session) error {
	symbols, _ := json.Marshal(sess.Symbols)
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET status=?, symbols=?, starting_cash=?, started_at=?, ended_at=?,
		 error=?, progress=?, config=COALESCE(?, config), result=COALESCE(?, result) WHERE id=?`,
		sess.Status, string(symbols), sess.StartingCash,
		nullableTime(sess.StartedAt), nullableTime(sess.EndedAt),
		sess.Error, sess.Progress, nullableJSON(sess.Config), nullableJSON(sess.Result), sess.ID)
	return err
}

// ClaimQueuedSession moves one queued session to running, atomically.
//
// The UPDATE ... WHERE id = (SELECT ...) form is what makes this safe with
// several workers: the database picks the row and marks it in one statement, so
// two workers cannot claim the same job.
func (s *SQLite) ClaimQueuedSession(ctx context.Context, kind model.SessionKind) (*model.Session, error) {
	now := time.Now().UnixNano()
	res, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET status = 'running', started_at = ?
		 WHERE id = (
		   SELECT id FROM sessions WHERE kind = ? AND status = 'queued'
		   ORDER BY created_at LIMIT 1
		 )`, now, kind)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return scanSession(s.db.QueryRowContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE kind = ? AND status = 'running' AND started_at = ?`,
		kind, now))
}

// --- session data ----------------------------------------------------------

func (s *SQLite) AppendFills(ctx context.Context, fills []model.Fill) error {
	if len(fills) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO fills (session_id, agent_id, ts, symbol, side, qty, price, fee, realized_pnl, vs_agent)
			 VALUES (?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, f := range fills {
			if _, err := stmt.ExecContext(ctx, f.SessionID, f.AgentID, f.TsNano, f.Symbol,
				f.Side, f.Qty, f.Price, f.Fee, f.RealizedPnL, boolInt(f.VsAgent)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SQLite) ListFills(ctx context.Context, sessionID string, agentID int64, limit int) ([]model.Fill, error) {
	if limit <= 0 {
		limit = 500
	}
	q := `SELECT id, session_id, agent_id, ts, symbol, side, qty, price, fee, realized_pnl, vs_agent
	      FROM fills WHERE session_id = ?`
	args := []any{sessionID}
	if agentID > 0 {
		q += ` AND agent_id = ?`
		args = append(args, agentID)
	}
	q += ` ORDER BY ts DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Fill
	for rows.Next() {
		var f model.Fill
		var vs int
		if err := rows.Scan(&f.ID, &f.SessionID, &f.AgentID, &f.TsNano, &f.Symbol,
			&f.Side, &f.Qty, &f.Price, &f.Fee, &f.RealizedPnL, &vs); err != nil {
			return nil, err
		}
		f.VsAgent = vs != 0
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *SQLite) AppendEquity(ctx context.Context, points []model.EquityPoint) error {
	if len(points) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx,
			`INSERT OR REPLACE INTO equity_points (session_id, agent_id, ts, equity, cash, gross_exposure, drawdown)
			 VALUES (?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, p := range points {
			if _, err := stmt.ExecContext(ctx, p.SessionID, p.AgentID, p.TsNano,
				p.Equity, p.Cash, p.GrossExposure, p.Drawdown); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SQLite) ListEquity(ctx context.Context, sessionID string, agentID int64) ([]model.EquityPoint, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT session_id, agent_id, ts, equity, cash, gross_exposure, drawdown
		 FROM equity_points WHERE session_id = ? AND agent_id = ? ORDER BY ts`,
		sessionID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.EquityPoint
	for rows.Next() {
		var p model.EquityPoint
		if err := rows.Scan(&p.SessionID, &p.AgentID, &p.TsNano, &p.Equity,
			&p.Cash, &p.GrossExposure, &p.Drawdown); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *SQLite) AppendReasoning(ctx context.Context, events []model.ReasoningEvent) error {
	if len(events) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO reasoning (session_id, agent_id, agent_name, ts, tick, thesis, explanation,
			 confidence, signals, decided_by, used_llm, model, latency_ms, actions, rejections)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, e := range events {
			actions, _ := json.Marshal(e.Actions)
			rejections, _ := json.Marshal(e.Rejections)
			signals := string(e.Signals)
			if signals == "" {
				signals = "{}"
			}
			if _, err := stmt.ExecContext(ctx, e.SessionID, e.AgentID, e.AgentName, e.TsNano,
				e.Tick, e.Thesis, e.Explanation, e.Confidence, signals, e.DecidedBy,
				boolInt(e.UsedLLM), e.Model, e.LatencyMs, string(actions), string(rejections)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SQLite) ListReasoning(ctx context.Context, sessionID string, limit int) ([]model.ReasoningEvent, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, agent_id, agent_name, ts, tick, thesis, explanation, confidence,
		 signals, decided_by, used_llm, model, latency_ms, actions, rejections
		 FROM reasoning WHERE session_id = ? ORDER BY id DESC LIMIT ?`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ReasoningEvent
	for rows.Next() {
		var e model.ReasoningEvent
		var signals, actions, rejections string
		var usedLLM int
		if err := rows.Scan(&e.ID, &e.SessionID, &e.AgentID, &e.AgentName, &e.TsNano, &e.Tick,
			&e.Thesis, &e.Explanation, &e.Confidence, &signals, &e.DecidedBy, &usedLLM,
			&e.Model, &e.LatencyMs, &actions, &rejections); err != nil {
			return nil, err
		}
		e.UsedLLM = usedLLM != 0
		e.Signals = json.RawMessage(signals)
		_ = json.Unmarshal([]byte(actions), &e.Actions)
		_ = json.Unmarshal([]byte(rejections), &e.Rejections)
		// A nil slice marshals to JSON `null`, not `[]`. Every consumer then
		// has to guard, and the one that forgets crashes — which is how the
		// dashboard first white-screened on an event that happened to have no
		// rejections. Normalise here so the API's contract is simply "always
		// an array".
		if e.Actions == nil {
			e.Actions = []string{}
		}
		if e.Rejections == nil {
			e.Rejections = []string{}
		}
		if len(e.Signals) == 0 {
			e.Signals = json.RawMessage(`{}`)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLite) AppendNote(ctx context.Context, n model.StrategyNote) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO strategy_notes (session_id, agent_id, ts, note, tag) VALUES (?,?,?,?,?)`,
		n.SessionID, n.AgentID, n.TsNano, n.Note, n.Tag)
	return err
}

func (s *SQLite) ListNotes(ctx context.Context, sessionID string, agentID int64, limit int) ([]model.StrategyNote, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT session_id, agent_id, ts, note, tag FROM strategy_notes
		 WHERE session_id = ? AND agent_id = ? ORDER BY ts DESC LIMIT ?`,
		sessionID, agentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.StrategyNote
	for rows.Next() {
		var n model.StrategyNote
		if err := rows.Scan(&n.SessionID, &n.AgentID, &n.TsNano, &n.Note, &n.Tag); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	// Oldest first: an agent reads its notes as a narrative.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// --- instruments -----------------------------------------------------------

func (s *SQLite) UpsertInstrument(ctx context.Context, i model.Instrument) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO instruments (symbol, class, settlement, venue, tick_size, lot_size,
		 quote_ccy, calendar_id, expiry, event_title, shortable, source)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(symbol) DO UPDATE SET class=excluded.class, settlement=excluded.settlement,
		 venue=excluded.venue, tick_size=excluded.tick_size, lot_size=excluded.lot_size,
		 quote_ccy=excluded.quote_ccy, calendar_id=excluded.calendar_id, expiry=excluded.expiry,
		 event_title=excluded.event_title, shortable=excluded.shortable, source=excluded.source`,
		i.Symbol, i.Class, i.Settlement, i.Venue, i.TickSize, i.LotSize,
		i.QuoteCcy, i.CalendarID, i.Expiry, i.EventTitle, boolInt(i.Shortable), i.Source)
	return err
}

func (s *SQLite) ListInstruments(ctx context.Context) ([]model.Instrument, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT symbol, class, settlement, venue, tick_size, lot_size, quote_ccy,
		 calendar_id, expiry, event_title, shortable, source FROM instruments ORDER BY symbol`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Instrument
	for rows.Next() {
		var i model.Instrument
		var shortable int
		if err := rows.Scan(&i.Symbol, &i.Class, &i.Settlement, &i.Venue, &i.TickSize,
			&i.LotSize, &i.QuoteCcy, &i.CalendarID, &i.Expiry, &i.EventTitle,
			&shortable, &i.Source); err != nil {
			return nil, err
		}
		i.Shortable = shortable != 0
		out = append(out, i)
	}
	return out, rows.Err()
}

// --- event log -------------------------------------------------------------

func (s *SQLite) AppendEvent(ctx context.Context, sessionID string, tsNano int64, kind string, payload json.RawMessage) error {
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO events (session_id, ts, kind, payload) VALUES (?,?,?,?)`,
		sessionID, tsNano, kind, string(payload))
	return err
}

func (s *SQLite) ListEvents(ctx context.Context, sessionID string, afterID int64, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, ts, kind, payload FROM events
		 WHERE session_id = ? AND id > ? ORDER BY id LIMIT ?`, sessionID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var payload string
		if err := rows.Scan(&e.ID, &e.SessionID, &e.TsNano, &e.Kind, &payload); err != nil {
			return nil, err
		}
		e.Payload = json.RawMessage(payload)
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- helpers ---------------------------------------------------------------

func (s *SQLite) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixNano()
}

// nullableJSON keeps COALESCE working: passing nil leaves the column alone
// rather than blanking it, which is what lets UpdateSession be called with a
// partially-populated session.
func nullableJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

var _ Store = (*SQLite)(nil)
