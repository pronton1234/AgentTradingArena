package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// --- live runs --------------------------------------------------------------

func (s *SQLite) CreateLiveRun(ctx context.Context, r *model.LiveRun) error {
	symbols, err := json.Marshal(r.Symbols)
	if err != nil {
		return err
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO live_runs
		 (id, owner_user_id, agent_id, agent_name, symbols, starting_cash,
		  tick_seconds, status, public, created_at, expires_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.OwnerUserID, r.AgentID, r.AgentName, string(symbols), r.StartingCash,
		r.TickSeconds, string(r.Status), boolToInt(r.Public),
		r.CreatedAt.UnixNano(), r.ExpiresAt.UnixNano())
	return err
}

func (s *SQLite) GetLiveRun(ctx context.Context, id string) (*model.LiveRun, error) {
	return scanLiveRun(s.db.QueryRowContext(ctx, liveRunColumns+` WHERE id = ?`, id))
}

// ListLiveRunsForUser returns somebody's runs, newest first.
func (s *SQLite) ListLiveRunsForUser(ctx context.Context, userID int64, limit int) ([]model.LiveRun, error) {
	if limit <= 0 {
		limit = 25
	}
	rows, err := s.db.QueryContext(ctx,
		liveRunColumns+` WHERE owner_user_id = ? ORDER BY created_at DESC LIMIT ?`, userID, limit)
	return collectLiveRuns(rows, err)
}

// ListPublicLiveRuns returns the runs whose owners chose to show them.
func (s *SQLite) ListPublicLiveRuns(ctx context.Context, limit int) ([]model.LiveRun, error) {
	if limit <= 0 {
		limit = 25
	}
	rows, err := s.db.QueryContext(ctx,
		liveRunColumns+` WHERE public = 1 AND status = 'running' ORDER BY created_at DESC LIMIT ?`, limit)
	return collectLiveRuns(rows, err)
}

// ListRunningLiveRuns is what the supervisor reconciles against at boot.
func (s *SQLite) ListRunningLiveRuns(ctx context.Context) ([]model.LiveRun, error) {
	rows, err := s.db.QueryContext(ctx, liveRunColumns+` WHERE status = 'running'`)
	return collectLiveRuns(rows, err)
}

// CountRunningLiveRunsForUser is what the plan's concurrency limit is measured
// against — how many are working now, not how many have ever been started.
func (s *SQLite) CountRunningLiveRunsForUser(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM live_runs WHERE owner_user_id = ? AND status = 'running'`,
		userID).Scan(&n)
	return n, err
}

// FinishLiveRun records how a run ended.
func (s *SQLite) FinishLiveRun(ctx context.Context, id string, status model.LiveRunStatus, reason string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE live_runs SET status = ?, error = ?, stopped_at = ? WHERE id = ?`,
		string(status), reason, time.Now().UnixNano(), id)
	return err
}

// SetLiveRunPublic shows or hides a run on the public arena.
func (s *SQLite) SetLiveRunPublic(ctx context.Context, id string, public bool) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE live_runs SET public = ? WHERE id = ?`, boolToInt(public), id)
	return err
}

const liveRunColumns = `SELECT id, owner_user_id, agent_id, agent_name, symbols, starting_cash,
	tick_seconds, status, public, error, created_at, expires_at, stopped_at FROM live_runs`

func collectLiveRuns(rows *sql.Rows, err error) ([]model.LiveRun, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.LiveRun{}
	for rows.Next() {
		r, err := scanLiveRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func scanLiveRun(row interface{ Scan(...any) error }) (*model.LiveRun, error) {
	var r model.LiveRun
	var symbols, status string
	var public int
	var created, expires int64
	var stopped sql.NullInt64

	err := row.Scan(&r.ID, &r.OwnerUserID, &r.AgentID, &r.AgentName, &symbols, &r.StartingCash,
		&r.TickSeconds, &status, &public, &r.Error, &created, &expires, &stopped)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	r.Status = model.LiveRunStatus(status)
	r.Public = public != 0
	r.CreatedAt = time.Unix(0, created)
	r.ExpiresAt = time.Unix(0, expires)
	if stopped.Valid {
		t := time.Unix(0, stopped.Int64)
		r.StoppedAt = &t
	}
	if err := json.Unmarshal([]byte(symbols), &r.Symbols); err != nil {
		r.Symbols = nil
	}
	return &r, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
