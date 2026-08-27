package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// --- users ------------------------------------------------------------------

// UpsertUserByEmail returns the account for an email, creating it on first use.
//
// Signing in and signing up are the same act here: there is no password to set,
// so a first-time magic link simply creates the account. That removes a whole
// screen and a whole class of "account already exists" errors.
func (s *SQLite) UpsertUserByEmail(ctx context.Context, email string) (*model.User, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, fmt.Errorf("an email address is required")
	}
	now := time.Now()

	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO users (email, handle, created_at, last_seen) VALUES (?,?,?,?)
		 ON CONFLICT(email) DO UPDATE SET last_seen = excluded.last_seen`,
		email, handleFor(email), now.UnixNano(), now.UnixNano()); err != nil {
		return nil, err
	}
	return scanUser(s.db.QueryRowContext(ctx, userColumns+` WHERE email = ?`, email))
}

func (s *SQLite) GetUser(ctx context.Context, id int64) (*model.User, error) {
	return scanUser(s.db.QueryRowContext(ctx, userColumns+` WHERE id = ?`, id))
}

// UserByStripeCustomer finds the account behind a Stripe customer.
//
// This is how a webhook, which knows only Stripe's identifiers, reaches the
// person it is about.
func (s *SQLite) UserByStripeCustomer(ctx context.Context, customerID string) (*model.User, error) {
	if customerID == "" {
		return nil, ErrNotFound
	}
	return scanUser(s.db.QueryRowContext(ctx, userColumns+` WHERE stripe_customer_id = ?`, customerID))
}

// SetUserBilling records what Stripe says about an account.
//
// Everything here comes from a webhook or from a subscription we just read
// back from Stripe. Nothing sets it from a browser request, because a tier the
// client can name is a tier the client can grant itself.
func (s *SQLite) SetUserBilling(ctx context.Context, userID int64, tier, customerID, status string, endsAt time.Time) error {
	var ends int64
	if !endsAt.IsZero() {
		ends = endsAt.UnixNano()
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE users SET tier = ?, stripe_customer_id = ?, subscription_status = ?, subscription_ends = ?
		 WHERE id = ?`,
		tier, customerID, status, ends, userID)
	return err
}

// CountBacktests counts a person's runs, optionally since a moment.
//
// A zero `since` counts the lifetime of the account, which is what the free
// plan's single run is measured against.
func (s *SQLite) CountBacktests(ctx context.Context, userID int64, since time.Time) (int, error) {
	if userID == 0 {
		return 0, nil
	}
	query := `SELECT COUNT(*) FROM sessions WHERE owner_user_id = ? AND kind = 'backtest'`
	args := []any{userID}
	if !since.IsZero() {
		query += ` AND created_at >= ?`
		args = append(args, since.UnixNano())
	}
	var n int
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&n)
	return n, err
}

// CountAgentsForUser counts the agents somebody currently has.
func (s *SQLite) CountAgentsForUser(ctx context.Context, userID int64) (int, error) {
	if userID == 0 {
		return 0, nil
	}
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agents WHERE owner_user_id = ? AND status != 'deleted'`, userID).Scan(&n)
	return n, err
}

const userColumns = `SELECT id, email, handle, created_at, last_seen,
	tier, stripe_customer_id, subscription_status, subscription_ends FROM users`

func scanUser(row interface{ Scan(...any) error }) (*model.User, error) {
	var u model.User
	var created, seen, ends int64
	err := row.Scan(&u.ID, &u.Email, &u.Handle, &created, &seen,
		&u.Tier, &u.StripeCustomerID, &u.SubscriptionStatus, &ends)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = time.Unix(0, created)
	u.LastSeen = time.Unix(0, seen)
	if ends > 0 {
		u.SubscriptionEnds = time.Unix(0, ends)
	}
	return &u, nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// handleFor derives a public display name from an email.
//
// A leaderboard showing full email addresses would publish everyone's contact
// details to anyone who visits, which is not what someone consents to by
// signing in.
func handleFor(email string) string {
	local, _, found := strings.Cut(email, "@")
	if !found || local == "" {
		return "player"
	}
	// Strip the +tag and anything that is not safely displayable.
	local, _, _ = strings.Cut(local, "+")
	var b strings.Builder
	for _, r := range local {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + 32)
		case r == '.' || r == '-' || r == '_':
			b.WriteRune('-')
		}
	}
	handle := strings.Trim(b.String(), "-")
	if handle == "" {
		return "player"
	}
	if len(handle) > 20 {
		handle = handle[:20]
	}
	return handle
}

// --- magic links ------------------------------------------------------------

func (s *SQLite) CreateMagicLink(ctx context.Context, link model.MagicLink) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO magic_links (token_hash, email, created_at, expires_at, used_at)
		 VALUES (?,?,?,?,NULL)`,
		link.TokenHash, normalizeEmail(link.Email),
		link.CreatedAt.UnixNano(), link.ExpiresAt.UnixNano())
	return err
}

// RedeemMagicLink consumes a link and returns the email it was issued for.
//
// The UPDATE ... WHERE used_at IS NULL AND expires_at > now form is what makes
// this single-use: two requests racing on the same link, or a link replayed
// from an inbox weeks later, affect zero rows and get ErrNotFound.
func (s *SQLite) RedeemMagicLink(ctx context.Context, tokenHash string) (string, error) {
	if tokenHash == "" {
		return "", ErrNotFound
	}
	now := time.Now().UnixNano()
	res, err := s.db.ExecContext(ctx,
		`UPDATE magic_links SET used_at = ?
		 WHERE token_hash = ? AND used_at IS NULL AND expires_at > ?`,
		now, tokenHash, now)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrNotFound
	}

	var email string
	if err := s.db.QueryRowContext(ctx,
		`SELECT email FROM magic_links WHERE token_hash = ?`, tokenHash).Scan(&email); err != nil {
		return "", err
	}

	// Opportunistic cleanup so the table does not grow forever.
	_, _ = s.db.ExecContext(ctx, `DELETE FROM magic_links WHERE expires_at < ?`, now)
	return email, nil
}

// --- login sessions ---------------------------------------------------------

func (s *SQLite) CreateLoginSession(ctx context.Context, sess model.LoginSession) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO login_sessions (token_hash, user_id, created_at, expires_at)
		 VALUES (?,?,?,?)`,
		sess.TokenHash, sess.UserID, sess.CreatedAt.UnixNano(), sess.ExpiresAt.UnixNano())
	return err
}

func (s *SQLite) UserBySessionToken(ctx context.Context, tokenHash string) (*model.User, error) {
	if tokenHash == "" {
		return nil, ErrNotFound
	}
	user, err := scanUser(s.db.QueryRowContext(ctx,
		`SELECT u.id, u.email, u.handle, u.created_at, u.last_seen,
		        u.tier, u.stripe_customer_id, u.subscription_status, u.subscription_ends
		 FROM login_sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = ? AND s.expires_at > ?`,
		tokenHash, time.Now().UnixNano()))
	if err != nil {
		return nil, err
	}
	// Cheap liveness signal; not worth its own write path.
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET last_seen = ? WHERE id = ?`,
		time.Now().UnixNano(), user.ID)
	return user, nil
}

func (s *SQLite) DeleteLoginSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// --- agent ownership --------------------------------------------------------

func (s *SQLite) ListAgentsForUser(ctx context.Context, userID int64) ([]model.Agent, error) {
	if userID <= 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+agentCols+` FROM agents WHERE owner_user_id = ? ORDER BY id DESC`, userID)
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

var _ = json.Marshal
