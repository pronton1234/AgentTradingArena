package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// ErrNoVersion is returned when a requested revision does not exist.
var ErrNoVersion = errors.New("no such version")

// SaveAgentVersion records a new revision and makes it the current one.
//
// The version number is assigned here rather than by the caller: two browser
// tabs saving at once would otherwise pick the same number, and the UNIQUE
// constraint would turn that into an error the user cannot act on. Inside one
// transaction, max+1 is correct.
func (s *SQLite) SaveAgentVersion(ctx context.Context, v *model.AgentVersion) error {
	if v.AgentID == 0 {
		return errors.New("a version needs an agent")
	}
	if v.Code == "" {
		return errors.New("a version needs code")
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now().UTC()
	}
	graph := string(v.Graph)
	if graph == "" {
		graph = "{}"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var next int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) + 1 FROM agent_versions WHERE agent_id = ?`,
		v.AgentID).Scan(&next); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE agent_versions SET is_current = 0 WHERE agent_id = ?`, v.AgentID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO agent_versions (agent_id, version, code, description, summary, graph, is_current, created_at)
		 VALUES (?,?,?,?,?,?,1,?)`,
		v.AgentID, next, v.Code, v.Description, v.Summary, graph, v.CreatedAt.UnixNano())
	if err != nil {
		return err
	}
	if v.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	v.Version = next
	v.IsCurrent = true
	return tx.Commit()
}

const versionColumns = `id, agent_id, version, code, description, summary, graph, is_current, created_at`

func scanVersion(row interface{ Scan(...any) error }) (*model.AgentVersion, error) {
	var v model.AgentVersion
	var graph string
	var current int
	var created int64
	if err := row.Scan(&v.ID, &v.AgentID, &v.Version, &v.Code, &v.Description,
		&v.Summary, &graph, &current, &created); err != nil {
		return nil, err
	}
	v.Graph = json.RawMessage(graph)
	v.IsCurrent = current != 0
	v.CreatedAt = time.Unix(0, created).UTC()
	return &v, nil
}

// CurrentAgentVersion returns the revision an agent runs today.
func (s *SQLite) CurrentAgentVersion(ctx context.Context, agentID int64) (*model.AgentVersion, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+versionColumns+` FROM agent_versions
		 WHERE agent_id = ? AND is_current = 1`, agentID)
	v, err := scanVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoVersion
	}
	return v, err
}

// GetAgentVersion returns one specific revision.
func (s *SQLite) GetAgentVersion(ctx context.Context, agentID int64, version int) (*model.AgentVersion, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+versionColumns+` FROM agent_versions
		 WHERE agent_id = ? AND version = ?`, agentID, version)
	v, err := scanVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoVersion
	}
	return v, err
}

// ListAgentVersions returns every revision, newest first.
//
// Code is omitted: the history list shows dates and summaries, and shipping
// every revision of every agent to draw it would be wasteful. Fetch one with
// GetAgentVersion.
func (s *SQLite) ListAgentVersions(ctx context.Context, agentID int64) ([]model.AgentVersion, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, agent_id, version, description, summary, graph, is_current, created_at
		 FROM agent_versions WHERE agent_id = ? ORDER BY version DESC`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.AgentVersion{}
	for rows.Next() {
		var v model.AgentVersion
		var graph string
		var current int
		var created int64
		if err := rows.Scan(&v.ID, &v.AgentID, &v.Version, &v.Description,
			&v.Summary, &graph, &current, &created); err != nil {
			return nil, err
		}
		v.Graph = json.RawMessage(graph)
		v.IsCurrent = current != 0
		v.CreatedAt = time.Unix(0, created).UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

// RestoreAgentVersion makes an older revision current again.
//
// It copies the old code forward as a new revision rather than moving the
// pointer back. History stays append-only, so "what was running last Tuesday"
// keeps a single answer, and a rollback can itself be rolled back.
func (s *SQLite) RestoreAgentVersion(ctx context.Context, agentID int64, version int) (*model.AgentVersion, error) {
	old, err := s.GetAgentVersion(ctx, agentID, version)
	if err != nil {
		return nil, err
	}
	restored := &model.AgentVersion{
		AgentID:     agentID,
		Code:        old.Code,
		Description: old.Description,
		Summary:     old.Summary,
		Graph:       old.Graph,
	}
	if restored.Description == "" {
		restored.Description = fmt.Sprintf("restored from version %d", version)
	}
	if err := s.SaveAgentVersion(ctx, restored); err != nil {
		return nil, err
	}
	return restored, nil
}
