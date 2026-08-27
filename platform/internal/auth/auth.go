// Package auth signs people in with an emailed link.
//
// No passwords. There is nothing here worth stealing a password for, and not
// storing one removes a whole category of obligation: no hashing policy, no
// reset flow, no breach to disclose. What is stored is a hash of a session
// cookie and a hash of a single-use link token, so a copy of the database does
// not let anyone sign in as anybody.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

const (
	// A link is useful for long enough to switch to an email client and back,
	// and no longer. Emails sit in inboxes and get forwarded.
	linkLifetime = 20 * time.Minute
	// Sessions last long enough that a returning visitor is not asked again,
	// short enough that a shared machine is not a standing invitation.
	sessionLifetime = 30 * 24 * time.Hour
	SessionCookie   = "arena_session"
)

var (
	ErrBadEmail    = errors.New("that does not look like an email address")
	ErrBadLink     = errors.New("this link has expired or has already been used")
	ErrRateLimited = errors.New("too many sign-in requests; try again in a minute")
)

// Mailer delivers the sign-in link.
type Mailer interface {
	Send(ctx context.Context, to, subject, textBody string) error
}

type Service struct {
	store  store.Store
	mailer Mailer
	log    *slog.Logger
	// Absolute base URL the link should point at.
	baseURL string

	// One request per address per interval. Without it, anyone can use this
	// endpoint to send mail to a stranger repeatedly.
	mu       sync.Mutex
	lastSent map[string]time.Time
}

func New(st store.Store, mailer Mailer, baseURL string, log *slog.Logger) *Service {
	return &Service{
		store:    st,
		mailer:   mailer,
		log:      log,
		baseURL:  strings.TrimRight(baseURL, "/"),
		lastSent: map[string]time.Time{},
	}
}

// RequestLink emails a single-use sign-in link.
//
// Callers should report success regardless of the outcome: telling an anonymous
// visitor whether an address is rate limited, or exists, is an account
// enumeration oracle. The error return is for logging, not for the response.
func (s *Service) RequestLink(ctx context.Context, email string) error {
	addr, err := mail.ParseAddress(strings.TrimSpace(email))
	if err != nil {
		return ErrBadEmail
	}
	normalized := strings.ToLower(addr.Address)

	s.mu.Lock()
	last, seen := s.lastSent[normalized]
	if seen && time.Since(last) < time.Minute {
		s.mu.Unlock()
		return ErrRateLimited
	}
	s.lastSent[normalized] = time.Now()
	if len(s.lastSent) > 10_000 {
		for k, v := range s.lastSent {
			if time.Since(v) > time.Hour {
				delete(s.lastSent, k)
			}
		}
	}
	s.mu.Unlock()

	token := randomToken()
	if err := s.store.CreateMagicLink(ctx, model.MagicLink{
		TokenHash: hashToken(token),
		Email:     normalized,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(linkLifetime),
	}); err != nil {
		return fmt.Errorf("storing the sign-in link: %w", err)
	}

	link := fmt.Sprintf("%s/api/auth/callback?token=%s", s.baseURL, token)
	body := fmt.Sprintf(`Sign in to Agent Trading Arena.

%s

This link works once and expires in 20 minutes.
If you did not ask to sign in, you can ignore this email — nothing was created.
`, link)

	if err := s.mailer.Send(ctx, normalized, "Your sign-in link", body); err != nil {
		return fmt.Errorf("sending the sign-in link: %w", err)
	}
	return nil
}

// Redeem consumes a link token and returns a session cookie value.
func (s *Service) Redeem(ctx context.Context, token string) (*model.User, string, error) {
	email, err := s.store.RedeemMagicLink(ctx, hashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", ErrBadLink
	}
	if err != nil {
		return nil, "", err
	}

	return s.SignIn(ctx, email)
}

// SignIn creates a session for an address whose ownership has already been
// established — by redeeming an emailed link, or by Google confirming it.
//
// The address is the whole identity. Somebody who signs in with a link one day
// and with Google the next lands on the same account, and the platform stores
// no per-provider identifier it would then have to keep in sync.
func (s *Service) SignIn(ctx context.Context, email string) (*model.User, string, error) {
	user, err := s.store.UpsertUserByEmail(ctx, email)
	if err != nil {
		return nil, "", err
	}

	sessionToken := randomToken()
	if err := s.store.CreateLoginSession(ctx, model.LoginSession{
		TokenHash: hashToken(sessionToken),
		UserID:    user.ID,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(sessionLifetime),
	}); err != nil {
		return nil, "", err
	}
	return user, sessionToken, nil
}

// constantTimeEqual compares two secrets without leaking where they diverge.
func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// CanEmail reports whether a sign-in link will actually be delivered.
//
// Without a mail provider the link is printed to the server log, which is
// useful in development and useless to a visitor: they are told to check their
// inbox and nothing ever arrives. The front end asks so it can offer the
// methods that work rather than the ones that are merely implemented.
func (s *Service) CanEmail() bool {
	if s == nil {
		return false
	}
	_, logOnly := s.mailer.(LogMailer)
	return s.mailer != nil && !logOnly
}

func (s *Service) UserFromRequest(r *http.Request) (*model.User, bool) {
	cookie, err := r.Cookie(SessionCookie)
	if err != nil || cookie.Value == "" {
		return nil, false
	}
	user, err := s.store.UserBySessionToken(r.Context(), hashToken(cookie.Value))
	if err != nil {
		return nil, false
	}
	return user, true
}

func (s *Service) SignOut(ctx context.Context, token string) error {
	return s.store.DeleteLoginSession(ctx, hashToken(token))
}

// SetSessionCookie writes the session cookie.
//
// HttpOnly so a script cannot read it; SameSite=Lax so it survives following
// the emailed link but is not attached to cross-site form posts; Secure
// whenever the site is served over HTTPS.
func SetSessionCookie(w http.ResponseWriter, token string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(sessionLifetime),
	})
}

func ClearSessionCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// randomToken returns 256 bits of system randomness, URL-safe.
func randomToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic("system randomness unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// hashToken is what gets stored. SHA-256 rather than a password hash is correct
// here: the token is 256 bits of randomness, so there is no dictionary to
// attack and no reason to pay the cost of a slow hash on every request.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
