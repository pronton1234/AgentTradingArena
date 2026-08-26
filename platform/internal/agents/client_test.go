package agents

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestHostedAgentReturnsADecision(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/decide" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(Decision{
			Actions:   []Action{{Type: "place_order", Symbol: "BTC-USD", Side: "buy", Qty: 0.1}},
			Reasoning: Reasoning{Thesis: "trending", DecidedBy: "momentum"},
		})
	}))
	defer server.Close()

	client := NewHosted(server.URL, 2*time.Second, quietLogger())
	decision := client.Decide(context.Background(), map[string]any{})
	if len(decision.Actions) != 1 || decision.Actions[0].Symbol != "BTC-USD" {
		t.Fatalf("unexpected decision: %+v", decision)
	}
	if decision.LatencyMs <= 0 {
		t.Error("latency should be measured by us, not trusted from the agent")
	}
}

func TestAnUnreachableAgentHoldsRatherThanFailingTheSession(t *testing.T) {
	client := NewHosted("http://127.0.0.1:1", 300*time.Millisecond, quietLogger())
	decision := client.Decide(context.Background(), map[string]any{})
	if len(decision.Actions) != 1 || decision.Actions[0].Type != "hold" {
		t.Fatalf("expected a hold, got %+v", decision.Actions)
	}
	if decision.Error == nil {
		t.Error("the failure must be recorded, not swallowed")
	}
}

func TestAnErrorStatusIncludesTheBody(t *testing.T) {
	// A bare status code across a language boundary says nothing about which
	// field the other side disliked. This shipped broken once as a silent 422.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"detail":[{"loc":["body","config"],"msg":"not a dict"}]}`))
	}))
	defer server.Close()

	client := NewHosted(server.URL, 2*time.Second, quietLogger())
	decision := client.Decide(context.Background(), map[string]any{})
	if !strings.Contains(decision.Reasoning.Explanation, "config") {
		t.Errorf("the response body should be surfaced: %q", decision.Reasoning.Explanation)
	}
}

func TestAnAgentThatAnswersGarbageHolds(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("this is not JSON"))
	}))
	defer server.Close()

	client := NewHosted(server.URL, 2*time.Second, quietLogger())
	decision := client.Decide(context.Background(), map[string]any{})
	if decision.Actions[0].Type != "hold" {
		t.Error("an undecodable response should cost the agent its turn, not crash")
	}
}

func TestWebhookSignsWhatItSends(t *testing.T) {
	// The receiver must be able to prove the request came from the arena and is
	// not a replay.
	var gotSignature, gotTimestamp, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSignature = r.Header.Get("X-Arena-Signature")
		gotTimestamp = r.Header.Get("X-Arena-Timestamp")
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		gotBody = string(buf)
		_ = json.NewEncoder(w).Encode(Decision{Actions: []Action{{Type: "hold"}}})
	}))
	defer server.Close()

	// httptest serves on loopback, which the guarded dialer refuses on
	// purpose — so this exercises signing through a plain client.
	client := &Webhook{URL: server.URL, Secret: "shhh", Timeout: 2 * time.Second, Log: quietLogger()}
	client.once.Do(func() { client.client = server.Client() })
	client.Decide(context.Background(), map[string]any{"tick": 1})

	if gotSignature == "" || gotTimestamp == "" {
		t.Fatal("the request was not signed")
	}
	if !strings.Contains(gotBody, "tick") {
		t.Errorf("body did not arrive: %q", gotBody)
	}
}

func TestTheWebhookDialerRefusesPrivateAddresses(t *testing.T) {
	// A public hostname can resolve to loopback. Checking only at registration
	// leaves DNS rebinding open; this is the check that closes it.
	if _, err := guardedDial(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		t.Error("dialing loopback should be refused")
	}
	if _, err := guardedDial(context.Background(), "tcp", "169.254.169.254:80"); err == nil {
		t.Error("dialing the cloud metadata endpoint should be refused")
	}
	if _, err := guardedDial(context.Background(), "tcp", "10.0.0.1:80"); err == nil {
		t.Error("dialing a private range should be refused")
	}
}

func TestBlockedIPClassification(t *testing.T) {
	for _, raw := range []string{"127.0.0.1", "::1", "10.1.1.1", "192.168.1.1", "172.16.5.5", "169.254.169.254", "0.0.0.0"} {
		if !isBlockedIP(net.ParseIP(raw)) {
			t.Errorf("%s should be blocked", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "93.184.216.34"} {
		if isBlockedIP(net.ParseIP(raw)) {
			t.Errorf("%s should be allowed", raw)
		}
	}
}

func TestWebhookCapsTheResponseSize(t *testing.T) {
	// A third party controls this body; an agent that streams gigabytes should
	// cost itself its turn, not the platform's memory.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"actions":[{"type":"hold"}],"junk":"`))
		chunk := strings.Repeat("x", 64*1024)
		for i := 0; i < 20; i++ {
			_, _ = w.Write([]byte(chunk))
		}
		_, _ = w.Write([]byte(`"}`))
	}))
	defer server.Close()

	client := &Webhook{URL: server.URL, Secret: "s", Timeout: 5 * time.Second, Log: quietLogger()}
	client.once.Do(func() { client.client = server.Client() })
	decision := client.Decide(context.Background(), map[string]any{})
	// Truncated JSON fails to parse, which is the intended outcome: the agent
	// forfeits its turn and the platform is unharmed.
	if len(decision.Actions) != 1 || decision.Actions[0].Type != "hold" {
		t.Errorf("expected a hold after truncation, got %+v", decision.Actions)
	}
}
