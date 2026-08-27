package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pronton1234/agent-trading-arena/platform/internal/auth"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io_Discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type io_Discard struct{}

func (io_Discard) Write(p []byte) (int, error) { return len(p), nil }

// mux builds just enough server to exercise the auth routes.
func authMux(t *testing.T, google *auth.Google) http.Handler {
	t.Helper()
	s := &Server{Log: quietLogger(), Auth: &auth.Service{}, Google: google}
	mux := http.NewServeMux()
	s.registerAuthRoutes(mux)
	return mux
}

func TestAuthMethodsReflectsConfiguration(t *testing.T) {
	cases := map[string]struct {
		google *auth.Google
		want   bool
	}{
		"unconfigured": {&auth.Google{}, false},
		"nil":          {nil, false},
		"configured":   {&auth.Google{ClientID: "id", ClientSecret: "s", RedirectURL: "https://x/cb"}, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			authMux(t, tc.google).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/methods", nil))

			var body struct {
				Email  bool `json:"email"`
				Google bool `json:"google"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Google != tc.want {
				t.Errorf("google = %v, want %v", body.Google, tc.want)
			}
			// Email is offered only when a link would actually arrive. This
			// harness has no mail provider, so it must not be.
			if body.Email {
				t.Error("offered an emailed link with no way to send one")
			}
		})
	}
}

func TestGoogleStartRedirectsAndRemembersTheState(t *testing.T) {
	google := &auth.Google{ClientID: "cid", ClientSecret: "s", RedirectURL: "https://arena.test/api/auth/google/callback"}
	rec := httptest.NewRecorder()
	authMux(t, google).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/google", nil))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, "https://accounts.google.com/") {
		t.Fatalf("redirected to %q", location)
	}

	var state string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "arena_oauth_state" {
			state = c.Value
		}
	}
	if state == "" {
		t.Fatal("no state cookie was set, so the callback cannot be checked")
	}
	if !strings.Contains(location, "state="+state) {
		t.Fatal("the state in the redirect does not match the cookie")
	}
}

func TestGoogleStartOnAnUnconfiguredDeploymentSaysSoPlainly(t *testing.T) {
	rec := httptest.NewRecorder()
	authMux(t, &auth.Google{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/google", nil))

	if got := rec.Header().Get("Location"); got != "/?signin=unavailable" {
		t.Fatalf("Location = %q", got)
	}
}

// Every failure on the callback must land somebody back on the site rather than
// showing raw JSON: this URL is reached by a top-level navigation, so whoever
// sees the outcome is a person.
func TestGoogleCallbackFailuresLandOnTheSite(t *testing.T) {
	google := &auth.Google{ClientID: "cid", ClientSecret: "s", RedirectURL: "https://x/cb"}

	cases := map[string]struct {
		query string
		want  string
	}{
		"declined on the consent screen": {"?error=access_denied", "/?signin=cancelled"},
		"no state at all":                {"?code=abc", "/?signin=expired"},
		"forged state":                   {"?code=abc&state=guessed", "/?signin=expired"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback"+tc.query, nil)
			authMux(t, google).ServeHTTP(rec, r)

			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			if got := rec.Header().Get("Location"); got != tc.want {
				t.Fatalf("Location = %q, want %q", got, tc.want)
			}
			if strings.Contains(rec.Body.String(), "{") {
				t.Error("the response body leaked JSON to a person")
			}
		})
	}
}
