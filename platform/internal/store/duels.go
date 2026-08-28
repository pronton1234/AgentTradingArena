package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/elo"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

var ErrNoDuel = errors.New("no such duel")

// --- ratings ---------------------------------------------------------------

// Rating returns an agent's standing, or a fresh one at the default.
//
// A missing row is not an error: every agent has a rating in every market from
// the moment it exists, and materialising it on first read means nothing has to
// remember to create one.
func (s *SQLite) Rating(ctx context.Context, agentID int64, market elo.Market) (elo.Rating, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT rating, games, wins, losses, draws, fixed
		 FROM ratings WHERE agent_id = ? AND market = ?`, agentID, market)

	r := elo.Rating{AgentID: agentID, Market: market, Rating: elo.Default}
	var fixed int
	err := row.Scan(&r.Rating, &r.Games, &r.Wins, &r.Losses, &r.Draws, &fixed)
	if errors.Is(err, sql.ErrNoRows) {
		return elo.Rating{AgentID: agentID, Market: market, Rating: elo.Default}, nil
	}
	if err != nil {
		return r, err
	}
	r.Fixed = fixed != 0
	return r, nil
}

func (s *SQLite) PutRating(ctx context.Context, r elo.Rating) error {
	fixed := 0
	if r.Fixed {
		fixed = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ratings (agent_id, market, rating, games, wins, losses, draws, fixed, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(agent_id, market) DO UPDATE SET
		   rating = excluded.rating, games = excluded.games, wins = excluded.wins,
		   losses = excluded.losses, draws = excluded.draws, fixed = excluded.fixed,
		   updated_at = excluded.updated_at`,
		r.AgentID, r.Market, r.Rating, r.Games, r.Wins, r.Losses, r.Draws, fixed,
		time.Now().UTC().UnixNano())
	return err
}

// Leaderboard returns one market's ladder, best first.
//
// Benchmarks appear even before anyone has played them. They are the rungs a
// newcomer is measuring against, and an empty board on a new deployment tells
// a visitor nothing about what the numbers mean.
func (s *SQLite) Leaderboard(ctx context.Context, market elo.Market, limit int) ([]model.LadderEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.agent_id, a.name, a.kind, a.owner_label,
		        r.rating, r.games, r.wins, r.losses, r.draws, r.fixed
		 FROM ratings r JOIN agents a ON a.id = r.agent_id
		 WHERE r.market = ? AND (r.games > 0 OR r.fixed = 1)
		 ORDER BY r.rating DESC, r.games DESC
		 LIMIT ?`, market, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.LadderEntry{}
	for rows.Next() {
		var e model.LadderEntry
		var fixed int
		if err := rows.Scan(&e.AgentID, &e.AgentName, &e.Kind, &e.OwnerLabel,
			&e.Rating, &e.Games, &e.Wins, &e.Losses, &e.Draws, &fixed); err != nil {
			return nil, err
		}
		e.Market = string(market)
		e.Fixed = fixed != 0
		e.Tier = elo.Tier(e.Rating)
		e.Rank = len(out) + 1
		out = append(out, e)
	}
	return out, rows.Err()
}

// RatedOpponents returns agents in a market that could be matched with the
// given rating, for auto-pairing.
func (s *SQLite) RatedOpponents(ctx context.Context, market elo.Market, exclude int64, rating float64) ([]model.LadderEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.agent_id, a.name, a.kind, a.owner_label, r.rating, r.games, r.fixed
		 FROM ratings r JOIN agents a ON a.id = r.agent_id
		 WHERE r.market = ? AND r.agent_id != ? AND a.status = 'active'
		   AND abs(r.rating - ?) <= ?
		 ORDER BY abs(r.rating - ?)
		 LIMIT 25`, market, exclude, rating, elo.FairRange, rating)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.LadderEntry{}
	for rows.Next() {
		var e model.LadderEntry
		var fixed int
		if err := rows.Scan(&e.AgentID, &e.AgentName, &e.Kind, &e.OwnerLabel,
			&e.Rating, &e.Games, &fixed); err != nil {
			return nil, err
		}
		e.Market = string(market)
		e.Fixed = fixed != 0
		e.Tier = elo.Tier(e.Rating)
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- duels -----------------------------------------------------------------

func (s *SQLite) CreateDuel(ctx context.Context, d *model.Duel) error {
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	interference := 0
	if d.Interference {
		interference = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO duels (id, market, seed, challenger_id, opponent_id, interference,
		                    sector, status, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		d.ID, d.Market, d.Seed, d.ChallengerID, d.OpponentID, interference,
		d.Sector, d.Status, d.CreatedAt.UnixNano())
	return err
}

// FinishDuel stores the outcome and the full replay.
func (s *SQLite) FinishDuel(ctx context.Context, id string, d model.DuelOutcome, result json.RawMessage) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE duels SET status = 'done', outcome = ?, margin = ?, from_ts = ?, to_ts = ?,
		        result = ?, finished_at = ?
		 WHERE id = ?`,
		d.Outcome, d.Margin, d.FromTs, d.ToTs, string(result),
		time.Now().UTC().UnixNano(), id)
	return err
}

func (s *SQLite) FailDuel(ctx context.Context, id, reason string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE duels SET status = 'failed', error = ?, finished_at = ? WHERE id = ?`,
		reason, time.Now().UTC().UnixNano(), id)
	return err
}

const duelColumns = `id, market, seed, challenger_id, opponent_id, interference, sector, status,
	outcome, margin, from_ts, to_ts, error, created_at, finished_at`

func scanDuel(row interface{ Scan(...any) error }) (*model.Duel, error) {
	var d model.Duel
	var interference int
	var created, finished int64
	err := row.Scan(&d.ID, &d.Market, &d.Seed, &d.ChallengerID, &d.OpponentID,
		&interference, &d.Sector, &d.Status, &d.Outcome, &d.Margin, &d.FromTs, &d.ToTs,
		&d.Error, &created, &finished)
	if err != nil {
		return nil, err
	}
	d.Interference = interference != 0
	d.CreatedAt = time.Unix(0, created).UTC()
	if finished > 0 {
		t := time.Unix(0, finished).UTC()
		d.FinishedAt = &t
	}
	return &d, nil
}

// GetDuel returns a duel without its replay, which is large.
func (s *SQLite) GetDuel(ctx context.Context, id string) (*model.Duel, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+duelColumns+` FROM duels WHERE id = ?`, id)
	d, err := scanDuel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoDuel
	}
	return d, err
}

// DuelReplay returns the stored result, which is what the browser animates.
func (s *SQLite) DuelReplay(ctx context.Context, id string) (json.RawMessage, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT result FROM duels WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoDuel
	}
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, ErrNoDuel
	}
	return json.RawMessage(raw), nil
}

// ListDuels returns recent duels, newest first. Zero agentID means all of them.
func (s *SQLite) ListDuels(ctx context.Context, agentID int64, limit int) ([]model.Duel, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query := `SELECT ` + duelColumns + ` FROM duels ORDER BY created_at DESC LIMIT ?`
	args := []any{limit}
	if agentID != 0 {
		query = `SELECT ` + duelColumns + ` FROM duels
		         WHERE challenger_id = ? OR opponent_id = ?
		         ORDER BY created_at DESC LIMIT ?`
		args = []any{agentID, agentID, limit}
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.Duel{}
	for rows.Next() {
		d, err := scanDuel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}
