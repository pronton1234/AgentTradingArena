package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	googleAuthEndpoint = "https://accounts.google.com/o/oauth2/v2/auth"

	// The cookie that carries the CSRF state between the redirect out and the
	// callback back. Short-lived: it is only in flight for as long as somebody
	// spends on Google's consent screen.
	stateCookie   = "arena_oauth_state"
	stateLifetime = 10 * time.Minute
)

// The token endpoint, as a variable so the tests can stand a server in front
// of it. Nothing outside this package can reach it.
var googleTokenEndpointForTest = "https://oauth2.googleapis.com/token"

var (
	ErrOAuthUnconfigured = errors.New("google sign-in is not configured on this deployment")
	ErrOAuthState        = errors.New("that sign-in did not come from here — start again")
	ErrOAuthDenied       = errors.New("google did not confirm an email address for that account")
)

// Google signs people in with their Google account.
//
// The identity we take from Google is the verified email address and nothing
// else. That means a person who signs in with a link one day and with Google
// the next lands on the same account, and it means we store no third-party
// identifiers we would then have to keep in sync.
type Google struct {
	ClientID     string
	ClientSecret string
	// Where Google sends them back. Must match a redirect URI registered on the
	// OAuth client exactly, including scheme and trailing path.
	RedirectURL string

	// HTTP is the client used for the token exchange. Nil means the default.
	HTTP *http.Client
}

// Configured reports whether sign-in with Google can work here.
//
// A deployment without credentials is a normal state, not an error: local work
// and the test suite both run without them, and the front end simply does not
// offer the button.
func (g *Google) Configured() bool {
	return g != nil && g.ClientID != "" && g.ClientSecret != "" && g.RedirectURL != ""
}

// Start returns the URL to send somebody to, and the state to remember.
//
// The state is unguessable and is checked on the way back. Without it, an
// attacker can complete their own Google sign-in in a victim's browser and
// leave them logged into the attacker's account — which sounds harmless until
// the victim starts building agents in it.
func (g *Google) Start() (redirect string, state string, err error) {
	if !g.Configured() {
		return "", "", ErrOAuthUnconfigured
	}
	state = randomToken()
	q := url.Values{
		"client_id":     {g.ClientID},
		"redirect_uri":  {g.RedirectURL},
		"response_type": {"code"},
		"scope":         {"openid email"},
		"state":         {state},
		// Somebody with several Google accounts should be asked which one,
		// rather than silently signed in as whichever the browser saw last.
		"prompt": {"select_account"},
	}
	return googleAuthEndpoint + "?" + q.Encode(), state, nil
}

// Exchange trades the callback's code for the email address behind it.
func (g *Google) Exchange(ctx context.Context, code string) (string, error) {
	if !g.Configured() {
		return "", ErrOAuthUnconfigured
	}
	if code == "" {
		return "", ErrOAuthDenied
	}

	form := url.Values{
		"code":          {code},
		"client_id":     {g.ClientID},
		"client_secret": {g.ClientSecret},
		"redirect_uri":  {g.RedirectURL},
		"grant_type":    {"authorization_code"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenEndpointForTest,
		strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := g.HTTP
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("reaching google: %w", err)
	}
	defer resp.Body.Close()

	// Bounded: this is a fixed-shape token response, and an unbounded read of
	// somebody else's server is somebody else's decision about our memory.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("google refused the exchange: %s", strings.TrimSpace(string(body)))
	}

	var token struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &token); err != nil || token.IDToken == "" {
		return "", errors.New("google returned no id token")
	}
	return g.emailFromIDToken(token.IDToken)
}

// emailFromIDToken reads the claims and checks the ones that matter.
//
// The signature is deliberately not verified, and that is safe *only* because
// of how this token arrived: we asked Google's own token endpoint for it, over
// TLS, in a server-to-server request, authenticated with our client secret.
// Nothing untrusted touched it in between, so a signature check would be
// verifying Google against Google. Google's own documentation says as much.
//
// If this token ever starts arriving from the browser instead — an implicit
// flow, or a client-side One Tap credential — that reasoning evaporates and
// the signature must be checked against Google's JWKS before anything here is
// believed.
func (g *Google) emailFromIDToken(idToken string) (string, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return "", errors.New("google returned a malformed id token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("google returned a malformed id token")
	}

	var claims struct {
		Issuer   string `json:"iss"`
		Audience string `json:"aud"`
		Expiry   int64  `json:"exp"`
		Email    string `json:"email"`
		// Google will hand out an unverified address for some workspace
		// configurations. Treating one as proof of identity would let somebody
		// claim an address they do not control.
		EmailVerified bool `json:"email_verified"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", errors.New("google returned an id token we could not read")
	}

	if claims.Issuer != "accounts.google.com" && claims.Issuer != "https://accounts.google.com" {
		return "", fmt.Errorf("id token issued by %q, not google", claims.Issuer)
	}
	// The audience check is what stops a token minted for a different
	// application being replayed at ours.
	if claims.Audience != g.ClientID {
		return "", errors.New("id token was issued for a different application")
	}
	if claims.Expiry > 0 && time.Now().After(time.Unix(claims.Expiry, 0)) {
		return "", errors.New("id token has expired")
	}
	if claims.Email == "" || !claims.EmailVerified {
		return "", ErrOAuthDenied
	}
	return claims.Email, nil
}

// SetStateCookie remembers the CSRF state across the round trip to Google.
func SetStateCookie(w http.ResponseWriter, state string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookie,
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		// Lax, not Strict: the callback is a top-level navigation from
		// accounts.google.com, and Strict would withhold the cookie on exactly
		// the request that needs it.
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(stateLifetime),
		MaxAge:   int(stateLifetime.Seconds()),
	})
}

// CheckState compares the callback's state against the cookie and clears it.
//
// `secure` is the caller's judgement about whether this request arrived over
// HTTPS, which behind a reverse proxy is not the same question as whether this
// process terminated TLS.
func CheckState(w http.ResponseWriter, r *http.Request, got string, secure bool) error {
	defer clearStateCookie(w, secure)

	cookie, err := r.Cookie(stateCookie)
	if err != nil || cookie.Value == "" || got == "" {
		return ErrOAuthState
	}
	if !constantTimeEqual(cookie.Value, got) {
		return ErrOAuthState
	}
	return nil
}

func clearStateCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}
