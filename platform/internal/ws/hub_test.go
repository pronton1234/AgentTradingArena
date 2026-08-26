package ws

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func quiet() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func checkOrigin(t *testing.T, allowed []string, origin, host string) bool {
	t.Helper()
	hub := NewHub(quiet(), allowed)
	r := httptest.NewRequest(http.MethodGet, "http://"+host+"/ws", nil)
	r.Host = host
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return hub.upgrader.CheckOrigin(r)
}

func TestSameOriginIsAlwaysAllowed(t *testing.T) {
	// The platform serves the dashboard itself in production, so the page's
	// origin is this server. Requiring that to also appear in the CORS
	// allowlist is a configuration trap: the site loads, REST works, and only
	// the socket silently fails.
	if !checkOrigin(t, []string{"http://localhost:5173"}, "http://localhost:8080", "localhost:8080") {
		t.Error("a same-origin socket was refused")
	}
}

func TestAllowlistedOriginIsAllowed(t *testing.T) {
	if !checkOrigin(t, []string{"http://localhost:5173"}, "http://localhost:5173", "localhost:8080") {
		t.Error("the dev server origin was refused")
	}
}

func TestAForeignOriginIsRefused(t *testing.T) {
	// Without this, any page on the internet could open a socket to a
	// developer's local arena.
	if checkOrigin(t, []string{"http://localhost:5173"}, "https://evil.example", "localhost:8080") {
		t.Error("a foreign origin was allowed")
	}
}

func TestANonBrowserClientIsAllowed(t *testing.T) {
	if !checkOrigin(t, []string{"http://localhost:5173"}, "", "localhost:8080") {
		t.Error("a client sending no Origin was refused")
	}
}

func TestWildcardAllowsAnything(t *testing.T) {
	if !checkOrigin(t, []string{"*"}, "https://anywhere.example", "localhost:8080") {
		t.Error("wildcard did not allow a foreign origin")
	}
}

func TestDroppablePolicyProtectsEvents(t *testing.T) {
	// A stale price is worthless and another is along in a moment. A reasoning
	// event is unique and is the thing a viewer came to read.
	for _, topic := range []string{"prices", "prices:BTC-USD", "book", "book:ETH-USD"} {
		if !Droppable(topic) {
			t.Errorf("%s should be droppable under backpressure", topic)
		}
	}
	for _, topic := range []string{"reasoning", "trades", "leaderboard", "status"} {
		if Droppable(topic) {
			t.Errorf("%s must never be dropped", topic)
		}
	}
}
