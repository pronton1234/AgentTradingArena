package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// idToken builds an unsigned JWT with the given claims. The signature is never
// read — see the comment on emailFromIDToken — so a placeholder is honest here
// rather than misleading.
func idToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(payload) + ".signature-not-read"
}

func goodClaims(clientID string) map[string]any {
	return map[string]any{
		"iss":            "https://accounts.google.com",
		"aud":            clientID,
		"exp":            time.Now().Add(time.Hour).Unix(),
		"email":          "someone@example.com",
		"email_verified": true,
	}
}

func TestConfiguredNeedsEverything(t *testing.T) {
	var nilClient *Google
	if nilClient.Configured() {
		t.Fatal("a nil client reported itself as configured")
	}

	full := &Google{ClientID: "id", ClientSecret: "secret", RedirectURL: "https://x/cb"}
	if !full.Configured() {
		t.Fatal("a fully populated client reported itself as unconfigured")
	}

	for name, g := range map[string]*Google{
		"no id":       {ClientSecret: "secret", RedirectURL: "https://x/cb"},
		"no secret":   {ClientID: "id", RedirectURL: "https://x/cb"},
		"no redirect": {ClientID: "id", ClientSecret: "secret"},
	} {
		if g.Configured() {
			t.Errorf("%s: reported itself as configured", name)
		}
	}
}

func TestStartBuildsAConsentURL(t *testing.T) {
	g := &Google{ClientID: "client-123", ClientSecret: "s", RedirectURL: "https://arena.test/api/auth/google/callback"}

	redirect, state, err := g.Start()
	if err != nil {
		t.Fatal(err)
	}
	if state == "" {
		t.Fatal("no state was generated")
	}

	u, err := url.Parse(redirect)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "accounts.google.com" {
		t.Fatalf("sending people to %q", u.Host)
	}
	q := u.Query()
	for key, want := range map[string]string{
		"client_id":     "client-123",
		"redirect_uri":  "https://arena.test/api/auth/google/callback",
		"response_type": "code",
		"state":         state,
	} {
		if got := q.Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if !strings.Contains(q.Get("scope"), "email") {
		t.Errorf("scope %q does not ask for an email address", q.Get("scope"))
	}
}

func TestStartIsUnguessable(t *testing.T) {
	g := &Google{ClientID: "id", ClientSecret: "s", RedirectURL: "https://x/cb"}
	seen := map[string]bool{}
	for range 50 {
		_, state, err := g.Start()
		if err != nil {
			t.Fatal(err)
		}
		if seen[state] {
			t.Fatalf("state %q was generated twice", state)
		}
		seen[state] = true
	}
}

func TestUnconfiguredRefuses(t *testing.T) {
	g := &Google{}
	if _, _, err := g.Start(); err != ErrOAuthUnconfigured {
		t.Errorf("Start: %v, want ErrOAuthUnconfigured", err)
	}
	if _, err := g.Exchange(context.Background(), "code"); err != ErrOAuthUnconfigured {
		t.Errorf("Exchange: %v, want ErrOAuthUnconfigured", err)
	}
}

// tokenServer stands in for Google's token endpoint.
func tokenServer(t *testing.T, status int, body string) (*httptest.Server, *[]url.Values) {
	t.Helper()
	var seen []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		seen = append(seen, r.PostForm)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

// exchangeAgainst points the client at a stand-in endpoint. The endpoint is a
// package constant, so the test swaps it and puts it back.
func exchangeAgainst(t *testing.T, g *Google, srv *httptest.Server, code string) (string, error) {
	t.Helper()
	g.HTTP = srv.Client()
	original := googleTokenEndpointForTest
	googleTokenEndpointForTest = srv.URL
	t.Cleanup(func() { googleTokenEndpointForTest = original })
	return g.Exchange(context.Background(), code)
}

func TestExchangeReturnsTheVerifiedEmail(t *testing.T) {
	g := &Google{ClientID: "client-123", ClientSecret: "secret", RedirectURL: "https://x/cb"}
	body, _ := json.Marshal(map[string]any{"id_token": idToken(t, goodClaims("client-123"))})
	srv, posted := tokenServer(t, http.StatusOK, string(body))

	email, err := exchangeAgainst(t, g, srv, "the-code")
	if err != nil {
		t.Fatal(err)
	}
	if email != "someone@example.com" {
		t.Fatalf("email = %q", email)
	}

	form := (*posted)[0]
	if form.Get("code") != "the-code" || form.Get("client_secret") != "secret" {
		t.Fatalf("the exchange sent %v", form)
	}
	if form.Get("grant_type") != "authorization_code" {
		t.Errorf("grant_type = %q", form.Get("grant_type"))
	}
}

// The audience check is what stops a token minted for somebody else's Google
// application being replayed at ours.
func TestExchangeRefusesAnotherApplicationsToken(t *testing.T) {
	g := &Google{ClientID: "ours", ClientSecret: "s", RedirectURL: "https://x/cb"}
	body, _ := json.Marshal(map[string]any{"id_token": idToken(t, goodClaims("somebody-elses"))})
	srv, _ := tokenServer(t, http.StatusOK, string(body))

	if _, err := exchangeAgainst(t, g, srv, "code"); err == nil {
		t.Fatal("accepted a token issued for a different application")
	}
}

func TestExchangeRefusesUnverifiedAndExpired(t *testing.T) {
	for name, mutate := range map[string]func(map[string]any){
		"unverified email": func(c map[string]any) { c["email_verified"] = false },
		"no email":         func(c map[string]any) { delete(c, "email") },
		"expired":          func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() },
		"wrong issuer":     func(c map[string]any) { c["iss"] = "https://accounts.example.com" },
	} {
		t.Run(name, func(t *testing.T) {
			g := &Google{ClientID: "ours", ClientSecret: "s", RedirectURL: "https://x/cb"}
			claims := goodClaims("ours")
			mutate(claims)
			body, _ := json.Marshal(map[string]any{"id_token": idToken(t, claims)})
			srv, _ := tokenServer(t, http.StatusOK, string(body))

			if _, err := exchangeAgainst(t, g, srv, "code"); err == nil {
				t.Fatalf("accepted a token with %s", name)
			}
		})
	}
}

func TestExchangeSurvivesRubbish(t *testing.T) {
	for name, body := range map[string]string{
		"not json":       "<html>whoops</html>",
		"no id token":    `{"access_token":"x"}`,
		"malformed jwt":  `{"id_token":"not.a.jwt.at.all.really"}`,
		"unreadable jwt": `{"id_token":"aGk.bm90LWpzb24.sig"}`,
	} {
		t.Run(name, func(t *testing.T) {
			g := &Google{ClientID: "ours", ClientSecret: "s", RedirectURL: "https://x/cb"}
			srv, _ := tokenServer(t, http.StatusOK, body)
			if _, err := exchangeAgainst(t, g, srv, "code"); err == nil {
				t.Fatalf("accepted %s", name)
			}
		})
	}
}

func TestExchangeReportsARefusal(t *testing.T) {
	g := &Google{ClientID: "ours", ClientSecret: "s", RedirectURL: "https://x/cb"}
	srv, _ := tokenServer(t, http.StatusBadRequest, `{"error":"invalid_grant"}`)

	_, err := exchangeAgainst(t, g, srv, "stale-code")
	if err == nil {
		t.Fatal("a 400 from the token endpoint was treated as success")
	}
	if !strings.Contains(err.Error(), "invalid_grant") {
		t.Errorf("the error hides what google said: %v", err)
	}
}

// --- CSRF state ------------------------------------------------------------

func TestCheckStateAcceptsTheRoundTrip(t *testing.T) {
	out := httptest.NewRecorder()
	SetStateCookie(out, "the-state", false)

	back := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state=the-state", nil)
	for _, c := range out.Result().Cookies() {
		back.AddCookie(c)
	}

	rec := httptest.NewRecorder()
	if err := CheckState(rec, back, "the-state", false); err != nil {
		t.Fatalf("a genuine round trip was rejected: %v", err)
	}

	// The cookie is single use: it must be cleared whether or not it matched.
	var cleared bool
	for _, c := range rec.Result().Cookies() {
		if c.Name == stateCookie && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("the state cookie survived the callback")
	}
}

func TestCheckStateRejectsForgeries(t *testing.T) {
	withCookie := func(value string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/cb", nil)
		if value != "" {
			r.AddCookie(&http.Cookie{Name: stateCookie, Value: value})
		}
		return r
	}

	cases := map[string]struct {
		cookie string
		param  string
	}{
		"no cookie at all":    {"", "anything"},
		"no state parameter":  {"remembered", ""},
		"they do not match":   {"remembered", "guessed"},
		"neither is present":  {"", ""},
		"attacker's own code": {"remembered", "remembered-but-longer"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if err := CheckState(httptest.NewRecorder(), withCookie(tc.cookie), tc.param, false); err != ErrOAuthState {
				t.Fatalf("err = %v, want ErrOAuthState", err)
			}
		})
	}
}

func TestStateCookieIsNotReadableByScript(t *testing.T) {
	rec := httptest.NewRecorder()
	SetStateCookie(rec, "s", true)

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies", len(cookies))
	}
	c := cookies[0]
	if !c.HttpOnly {
		t.Error("the state cookie is readable by script")
	}
	if !c.Secure {
		t.Error("the state cookie is sent over plain HTTP")
	}
	// Strict would withhold the cookie on the top-level navigation back from
	// accounts.google.com, which is the one request that needs it.
	if c.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite = %v, want Lax", c.SameSite)
	}
}

// --- the whole handshake ---------------------------------------------------

// TestGoogleSignInReachesTheSameAccountAsALink is the property that makes the
// email the identity worth having: somebody who used a link on Monday and
// Google on Tuesday is the same person, with the same agents.
func TestGoogleSignInReachesTheSameAccountAsALink(t *testing.T) {
	ctx := context.Background()
	svc, mailer, _ := newService(t)

	if err := svc.RequestLink(ctx, "same@example.com"); err != nil {
		t.Fatal(err)
	}
	viaLink, _, err := svc.Redeem(ctx, mailer.lastToken(t))
	if err != nil {
		t.Fatal(err)
	}

	viaGoogle, session, err := svc.SignIn(ctx, "same@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if viaGoogle.ID != viaLink.ID {
		t.Fatalf("google sign-in created account %d, link created %d", viaGoogle.ID, viaLink.ID)
	}
	if session == "" {
		t.Fatal("no session was issued")
	}

	// And the session it issued actually works.
	r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: session})
	user, ok := svc.UserFromRequest(r)
	if !ok || user.ID != viaLink.ID {
		t.Fatalf("the session did not resolve to the account")
	}
}

func TestSignInCreatesAnAccountForANewGoogleUser(t *testing.T) {
	svc, _, _ := newService(t)
	user, _, err := svc.SignIn(context.Background(), "brand.new@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if user.ID == 0 || user.Handle == "" {
		t.Fatalf("account was not created properly: %+v", user)
	}
}
