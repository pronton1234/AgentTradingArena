package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// ErrNoModelKey means the user has not registered a key for that provider.
var ErrNoModelKey = errors.New("no model key is registered")

// PutModelKey stores or replaces a user's key for one provider.
//
// The caller passes ciphertext; this layer never sees a plaintext key and has
// no way to produce one, which is deliberate. A bug here cannot leak what it
// cannot decrypt.
func (s *SQLite) PutModelKey(ctx context.Context, k model.ModelKey) error {
	if k.UserID == 0 || k.Provider == "" || k.Ciphertext == "" {
		return errors.New("a model key needs an owner, a provider and a value")
	}
	if k.CreatedAt.IsZero() {
		k.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO model_keys (user_id, provider, ciphertext, fingerprint, hint, base_url, model, created_at)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON CONFLICT(user_id, provider) DO UPDATE SET
		   ciphertext = excluded.ciphertext,
		   fingerprint = excluded.fingerprint,
		   hint = excluded.hint,
		   base_url = excluded.base_url,
		   model = excluded.model,
		   created_at = excluded.created_at`,
		k.UserID, k.Provider, k.Ciphertext, k.Fingerprint, k.Hint,
		k.BaseURL, k.Model, k.CreatedAt.UnixNano())
	return err
}

// ListModelKeys returns a user's registered keys, without the ciphertext.
//
// Never the ciphertext: this feeds the settings page, and a key that is only
// ever decrypted on the brokered path cannot leak through a listing endpoint
// that never carries it.
func (s *SQLite) ListModelKeys(ctx context.Context, userID int64) ([]model.ModelKey, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, provider, fingerprint, hint, base_url, model, created_at
		 FROM model_keys WHERE user_id = ? ORDER BY provider`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.ModelKey{}
	for rows.Next() {
		var k model.ModelKey
		var created int64
		if err := rows.Scan(&k.ID, &k.UserID, &k.Provider, &k.Fingerprint,
			&k.Hint, &k.BaseURL, &k.Model, &created); err != nil {
			return nil, err
		}
		k.CreatedAt = time.Unix(0, created).UTC()
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *SQLite) DeleteModelKey(ctx context.Context, userID int64, provider string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM model_keys WHERE user_id = ? AND provider = ?`, userID, provider)
	return err
}

// ModelKeyForAgent resolves an agent to its owner's key.
//
// The sandbox knows only which agent is asking. The chain from there to a key
// runs entirely inside the platform, so a compromised sandbox that lies about
// an agent id gets somebody else's model call, not somebody else's key.
func (s *SQLite) ModelKeyForAgent(ctx context.Context, agentID int64) (provider, ciphertext, baseURL, modelName string, err error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT k.provider, k.ciphertext, k.base_url, k.model
		 FROM model_keys k
		 JOIN agents a ON a.owner_user_id = k.user_id
		 WHERE a.id = ?
		 ORDER BY k.id LIMIT 1`, agentID)
	err = row.Scan(&provider, &ciphertext, &baseURL, &modelName)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", "", ErrNoModelKey
	}
	return provider, ciphertext, baseURL, modelName, err
}
