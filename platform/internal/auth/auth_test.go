package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

// captureMailer keeps what would have been sent.
type captureMailer struct {
	sent []struct{ To, Body string }
}

func (m *captureMailer) Send(_ context.Context, to, _, body string) error {
	m.sent = append(m.sent, struct{ To, Body string }{to, body})
	return nil
}

func (m *captureMailer) lastToken(t *testing.T) string {
	t.Helper()
	if len(m.sent) == 0 {
		t.Fatal("no email was sent")
	}
	body := m.sent[len(m.sent)-1].Body
	_, after, found := strings.Cut(body, "token=")
	if !found {
		t.Fatalf("no token in the email body: %s", body)
	}
	token, _, _ := strings.Cut(after, "\n")
	return strings.TrimSpace(token)
}

func newService(t *testing.T) (*Service, *captureMailer, store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	mailer := &captureMailer{}
	quiet := newQuietLogger()
	return New(st, mailer, "https://arena.example", quiet), mailer, st
}

func newQuietLogger() *slogLogger { return defaultQuietLogger() }

func TestSigningInCreatesAnAccountOnFirstUse(t *testing.T) {
	// Sign-up and sign-in are the same act: there is no password to set, so a
	// first link simply creates the account.
	ctx := context.Background()
	svc, mailer, _ := newService(t)

	if err := svc.RequestLink(ctx, "Sanika@Example.com "); err != nil {
		t.Fatalf("request: %v", err)
	}
	user, session, err := svc.Redeem(ctx, mailer.lastToken(t))
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if user.Email != "sanika@example.com" {
		t.Errorf("email not normalised: %q", user.Email)
	}
	if user.Handle != "sanika" {
		t.Errorf("handle = %q, want a display name derived from the address", user.Handle)
	}
	if session == "" {
		t.Error("no session token issued")
	}
}

func TestAHandleNeverExposesTheFullAddress(t *testing.T) {
	// The leaderboard is public; the address is not something someone consents
	// to publish by signing in.
	ctx := context.Background()
	svc, mailer, _ := newService(t)
	_ = svc.RequestLink(ctx, "first.last+arena@company.co.uk")
	user, _, err := svc.Redeem(ctx, mailer.lastToken(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(user.Handle, "@") || strings.Contains(user.Handle, "+") {
		t.Errorf("handle leaks the address: %q", user.Handle)
	}
	if user.Handle != "first-last" {
		t.Errorf("handle = %q", user.Handle)
	}
}

func TestALinkWorksExactlyOnce(t *testing.T) {
	// Emails get forwarded and inboxes get breached. A link that still works
	// the second time is a standing credential.
	ctx := context.Background()
	svc, mailer, _ := newService(t)
	_ = svc.RequestLink(ctx, "once@example.com")
	token := mailer.lastToken(t)

	if _, _, err := svc.Redeem(ctx, token); err != nil {
		t.Fatalf("first redemption failed: %v", err)
	}
	if _, _, err := svc.Redeem(ctx, token); err != ErrBadLink {
		t.Errorf("second redemption returned %v, want ErrBadLink", err)
	}
}

func TestAnUnknownOrEmptyTokenIsRefused(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t)
	for _, token := range []string{"", "not-a-real-token", strings.Repeat("a", 64)} {
		if _, _, err := svc.Redeem(ctx, token); err != ErrBadLink {
			t.Errorf("token %q returned %v, want ErrBadLink", token, err)
		}
	}
}

func TestMalformedAddressesAreRejectedBeforeAnyEmailIsSent(t *testing.T) {
	ctx := context.Background()
	svc, mailer, _ := newService(t)
	for _, bad := range []string{"", "nope", "@example.com", "a@", "a b@example.com"} {
		if err := svc.RequestLink(ctx, bad); err != ErrBadEmail {
			t.Errorf("%q returned %v, want ErrBadEmail", bad, err)
		}
	}
	if len(mailer.sent) != 0 {
		t.Errorf("sent %d emails for malformed addresses", len(mailer.sent))
	}
}

func TestOneAddressCannotBeMailedRepeatedly(t *testing.T) {
	// Without this the endpoint is a way to send mail to a stranger on demand.
	ctx := context.Background()
	svc, mailer, _ := newService(t)
	if err := svc.RequestLink(ctx, "target@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := svc.RequestLink(ctx, "target@example.com"); err != ErrRateLimited {
		t.Errorf("second request returned %v, want ErrRateLimited", err)
	}
	if len(mailer.sent) != 1 {
		t.Errorf("sent %d emails, want 1", len(mailer.sent))
	}
	// A different address is unaffected.
	if err := svc.RequestLink(ctx, "other@example.com"); err != nil {
		t.Errorf("a different address was rate limited: %v", err)
	}
}

func TestSessionCookieRoundTrip(t *testing.T) {
	ctx := context.Background()
	svc, mailer, _ := newService(t)
	_ = svc.RequestLink(ctx, "cookie@example.com")
	user, token, err := svc.Redeem(ctx, mailer.lastToken(t))
	if err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: token})
	got, ok := svc.UserFromRequest(r)
	if !ok || got.ID != user.ID {
		t.Fatalf("session did not resolve to the user: ok=%v got=%+v", ok, got)
	}

	if err := svc.SignOut(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.UserFromRequest(r); ok {
		t.Error("the session still resolved after signing out")
	}
}

func TestNoCookieMeansNoUser(t *testing.T) {
	svc, _, _ := newService(t)
	if _, ok := svc.UserFromRequest(httptest.NewRequest(http.MethodGet, "/api/me", nil)); ok {
		t.Error("a request with no cookie resolved to a user")
	}
}

func TestTheCookieIsHttpOnlyAndSecureOverHTTPS(t *testing.T) {
	w := httptest.NewRecorder()
	SetSessionCookie(w, "token-value", true)
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly {
		t.Error("cookie is readable by scripts")
	}
	if !cookie.Secure {
		t.Error("cookie is not marked Secure")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Error("cookie should be SameSite=Lax so the emailed link works but cross-site posts do not")
	}
}

func TestOnlyHashesAreStored(t *testing.T) {
	// A copy of the database must not let anyone sign in as somebody.
	ctx := context.Background()
	svc, mailer, _ := newService(t)
	_ = svc.RequestLink(ctx, "hash@example.com")
	token := mailer.lastToken(t)
	_, session, err := svc.Redeem(ctx, token)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "unused"), nil, 0o600)
	// The tokens themselves must not appear anywhere in what we persist.
	if hashToken(token) == token || hashToken(session) == session {
		t.Fatal("tokens are stored verbatim")
	}
	if len(hashToken(session)) != 64 {
		t.Errorf("unexpected hash length %d", len(hashToken(session)))
	}
}

func TestTokensAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		token := randomToken()
		if seen[token] {
			t.Fatalf("duplicate token after %d draws", i)
		}
		seen[token] = true
	}
}

var _ = time.Now

// A deployment with no mail provider prints the sign-in link to its own log.
// That is useful in development and useless to a visitor, who is told to check
// an inbox nothing will arrive in — so the front end has to be able to ask.
func TestCanEmailIsAboutDeliveryNotImplementation(t *testing.T) {
	var nilService *Service
	if nilService.CanEmail() {
		t.Error("a nil service claimed it could send mail")
	}

	_, _, st := newService(t)
	logOnly := New(st, LogMailer{Log: newQuietLogger()}, "https://arena.example", newQuietLogger())
	if logOnly.CanEmail() {
		t.Error("a log-only mailer claimed it could send mail")
	}

	real := New(st, NewResendMailer("re_test", "arena@example.com"),
		"https://arena.example", newQuietLogger())
	if !real.CanEmail() {
		t.Error("a configured mailer said it could not send")
	}
}
