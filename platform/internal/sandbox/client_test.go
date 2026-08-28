package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// stubSandbox stands in for the service on the worker VM.
func stubSandbox(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return New(server.URL, 5*time.Second, quiet())
}

const okBody = `{
  "ok": true,
  "decision": {
    "actions": [{"type":"place_order","symbol":"BTC-USD","side":"buy","qty":0.5,"order_type":"market"}],
    "reasoning": {"thesis":"momentum is up","confidence":0.7}
  },
  "duration_ms": 42
}`

func TestASuccessfulDecisionComesBackIntact(t *testing.T) {
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, okBody)
	})
	d := c.Run(context.Background(), 0, "code", map[string]any{}, 0)

	if len(d.Actions) != 1 || d.Actions[0].Symbol != "BTC-USD" {
		t.Fatalf("actions = %+v", d.Actions)
	}
	if d.Reasoning.Thesis != "momentum is up" {
		t.Fatalf("thesis = %q", d.Reasoning.Thesis)
	}
	if d.Reasoning.DecidedBy != "sandbox" {
		t.Fatalf("decided_by = %q, want sandbox", d.Reasoning.DecidedBy)
	}
	if d.LatencyMs <= 0 {
		t.Error("latency was not recorded")
	}
}

func TestAFailedDecisionBecomesAHoldCarryingTheReason(t *testing.T) {
	// The author needs to know their agent divided by zero. A bare "hold" with
	// no explanation is the least useful thing we could report.
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ok":false,"error":"ZeroDivisionError: division by zero","error_kind":"ZeroDivisionError"}`)
	})
	d := c.Run(context.Background(), 0, "code", nil, 0)

	if len(d.Actions) != 1 || d.Actions[0].Type != "hold" {
		t.Fatalf("expected a hold, got %+v", d.Actions)
	}
	if !strings.Contains(d.Reasoning.Explanation, "division by zero") {
		t.Fatalf("the reason was lost: %q", d.Reasoning.Explanation)
	}
	if d.Reasoning.DecidedBy != "platform" {
		t.Fatalf("a platform-substituted hold must say so, got %q", d.Reasoning.DecidedBy)
	}
}

func TestAnUnreachableSandboxHoldsRatherThanFailing(t *testing.T) {
	c := New("http://127.0.0.1:1", 500*time.Millisecond, quiet())
	d := c.Run(context.Background(), 0, "code", nil, 0)
	if d.Actions[0].Type != "hold" {
		t.Fatal("an unreachable sandbox must not stop the tick")
	}
	if !strings.Contains(d.Reasoning.Explanation, "unavailable") {
		t.Fatalf("explanation = %q", d.Reasoning.Explanation)
	}
}

func TestASandboxThatHangsIsGivenUpOn(t *testing.T) {
	// The sandbox is supposed to stop the agent itself. This fires only when it
	// has failed to do even that, so the arena is never blocked by one agent.
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
	})
	c.Timeout = 300 * time.Millisecond

	started := time.Now()
	d := c.Run(context.Background(), 0, "code", nil, 0)
	elapsed := time.Since(started)

	if elapsed > 2*time.Second {
		t.Fatalf("waited %s for a hung sandbox", elapsed)
	}
	if d.Actions[0].Type != "hold" {
		t.Fatal("a hang must become a hold")
	}
	if !strings.Contains(d.Reasoning.Explanation, "in time") {
		t.Fatalf("explanation = %q", d.Reasoning.Explanation)
	}
}

func TestGarbageFromTheSandboxIsNotTrusted(t *testing.T) {
	// A compromised sandbox is the obvious way to attack the platform, so
	// nothing it returns is taken on faith.
	cases := map[string]string{
		"not json":           `<html>500</html>`,
		"ok but no decision": `{"ok":true,"decision":null}`,
		"ok but no actions":  `{"ok":true,"decision":{"actions":[],"reasoning":{}}}`,
		"empty body":         ``,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, body)
			})
			d := c.Run(context.Background(), 0, "code", nil, 0)
			if len(d.Actions) != 1 || d.Actions[0].Type != "hold" {
				t.Fatalf("expected a hold, got %+v", d.Actions)
			}
			if d.Reasoning.Explanation == "" {
				t.Error("no explanation given")
			}
		})
	}
}

func TestAnEnormousResponseIsTruncatedRatherThanRead(t *testing.T) {
	// Otherwise a sandbox returning an endless stream is a memory exhaustion
	// bug in the platform.
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":true,"stdout":"`))
		chunk := strings.Repeat("A", 64*1024)
		for i := 0; i < 200; i++ { // ~13MB, well past the cap
			w.Write([]byte(chunk))
		}
		w.Write([]byte(`"}`))
	})
	done := make(chan struct{})
	go func() {
		c.Run(context.Background(), 0, "code", nil, 0)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("reading an oversized response did not finish")
	}
}

func TestAnHTTPErrorIsReportedWithItsBody(t *testing.T) {
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, "all workers busy")
	})
	d := c.Run(context.Background(), 0, "code", nil, 0)
	if !strings.Contains(d.Reasoning.Explanation, "503") ||
		!strings.Contains(d.Reasoning.Explanation, "all workers busy") {
		t.Fatalf("explanation = %q", d.Reasoning.Explanation)
	}
}

func TestTheBudgetIsSentToTheSandbox(t *testing.T) {
	// A duel wants a short leash, and the sandbox is the thing that can enforce
	// it precisely.
	var got runRequest
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, okBody)
	})
	c.Run(context.Background(), 0, "the code", map[string]any{"tick": 4}, 2*time.Second)

	if got.TimeoutSeconds != 2 {
		t.Fatalf("timeout_seconds = %v, want 2", got.TimeoutSeconds)
	}
	if got.Code != "the code" {
		t.Fatalf("code = %q", got.Code)
	}
}

func TestACancelledContextStopsTheCall(t *testing.T) {
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d := c.Run(ctx, 0, "code", nil, 0)
	if d.Actions[0].Type != "hold" {
		t.Fatal("a cancelled context must produce a hold")
	}
}

// --- the agent adapter -----------------------------------------------------

func TestThreeFailuresInARowForfeit(t *testing.T) {
	failures := 0
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		failures++
		io.WriteString(w, `{"ok":false,"error":"still broken"}`)
	})
	a := &Agent{Name: "brittle", Code: "x", Client: c}

	for i := 1; i <= 2; i++ {
		a.Decide(context.Background(), nil)
		if a.Forfeited() {
			t.Fatalf("forfeited after %d failures; the limit is %d", i, StrikeLimit)
		}
	}
	a.Decide(context.Background(), nil)
	if !a.Forfeited() {
		t.Fatalf("did not forfeit after %d failures", StrikeLimit)
	}
}

func TestASuccessClearsTheCount(t *testing.T) {
	// One timeout under load is noise, not a broken agent.
	succeed := false
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		if succeed {
			io.WriteString(w, okBody)
			return
		}
		io.WriteString(w, `{"ok":false,"error":"transient"}`)
	})
	a := &Agent{Name: "flaky", Code: "x", Client: c}

	a.Decide(context.Background(), nil)
	a.Decide(context.Background(), nil)
	if a.ConsecutiveFailures() != 2 {
		t.Fatalf("failures = %d", a.ConsecutiveFailures())
	}

	succeed = true
	a.Decide(context.Background(), nil)
	if a.ConsecutiveFailures() != 0 {
		t.Fatalf("a success did not clear the count: %d", a.ConsecutiveFailures())
	}
}

func TestAnAgentsOwnHoldIsADecisionNotAFailure(t *testing.T) {
	// "Nothing worth trading today" is a strategy working, not an agent
	// breaking, and it must never count towards a forfeit.
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ok":true,"decision":{"actions":[{"type":"hold"}],
			"reasoning":{"thesis":"nothing worth trading","decided_by":"sandbox"}}}`)
	})
	a := &Agent{Name: "patient", Code: "x", Client: c}

	for i := 0; i < 5; i++ {
		a.Decide(context.Background(), nil)
	}
	if a.Forfeited() {
		t.Fatal("an agent that deliberately holds was forfeited")
	}
}

func TestHealthReportsAnUnreachableSandbox(t *testing.T) {
	c := New("http://127.0.0.1:1", 300*time.Millisecond, quiet())
	if err := c.Health(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
}

func TestHealthPassesAgainstAHealthyService(t *testing.T) {
	c := stubSandbox(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("health checked %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"status":"ok"}`)
	})
	if err := c.Health(context.Background()); err != nil {
		t.Fatalf("health: %v", err)
	}
}

// The history callback is anchored to the decision's own timestamp, taken from
// the bundle before the code runs. An agent that rewrites its own request
// cannot move it, because by then this has already been read.
func TestDecisionAnchorComesFromTheBundle(t *testing.T) {
	ts, interval := decisionAnchor(map[string]any{
		"ts":       int64(1735689600000000000),
		"interval": "1h",
	})
	if ts != 1735689600000000000 {
		t.Fatalf("ts = %d", ts)
	}
	if interval != "1h" {
		t.Fatalf("interval = %q", interval)
	}
}

// Failing closed costs an agent a lookup. Failing open would let it read the
// future, so an unrecognisable bundle yields nothing rather than "now".
func TestAnUnreadableBundleAnchorsToNothing(t *testing.T) {
	for name, request := range map[string]any{
		"no timestamp":  map[string]any{"agent_id": 1},
		"not an object": "hello",
		"nil":           nil,
	} {
		t.Run(name, func(t *testing.T) {
			ts, _ := decisionAnchor(request)
			if ts != 0 {
				t.Fatalf("anchored to %d, which would serve history from somewhere", ts)
			}
		})
	}
}

func TestIntervalDefaultsToDaily(t *testing.T) {
	_, interval := decisionAnchor(map[string]any{"ts": int64(1)})
	if interval != "1d" {
		t.Fatalf("interval = %q", interval)
	}
}
