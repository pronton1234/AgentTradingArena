// Package sandbox runs user-submitted agent code somewhere it cannot do harm.
//
// The code itself executes on a separate machine, in a container with no
// network, a read-only filesystem and a pid ceiling. This package is the
// platform's side of that: it posts the code and one decision request, waits no
// longer than it said it would, and converts whatever comes back into the same
// Decision every other agent kind produces.
//
// The guiding rule is that nothing the sandbox returns is trusted. It is
// running a stranger's program, and a compromised sandbox would be the obvious
// thing to use to attack the platform — so the response is size-bounded,
// decoded strictly, and reduced to a hold if any of it is surprising.
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/agents"
)

// MaxResponseBytes bounds what we will read back from a decision.
//
// A decision is a few kilobytes. This is four megabytes because the sandbox
// also returns whatever the agent printed, and someone debugging with print()
// in a loop should get their output truncated rather than their agent
// disqualified.
const MaxResponseBytes = 4 << 20

// Client asks the sandbox service to run one decision.
type Client struct {
	BaseURL string
	// Timeout is the platform's patience, and is deliberately longer than the
	// sandbox's own: the sandbox is supposed to stop the agent and explain
	// why, and only if it fails to do even that should this fire.
	Timeout time.Duration
	Log     *slog.Logger

	http *http.Client
	once sync.Once
}

func New(baseURL string, timeout time.Duration, log *slog.Logger) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Timeout: timeout, Log: log}
}

func (c *Client) init() {
	c.once.Do(func() {
		if c.Timeout <= 0 {
			c.Timeout = 30 * time.Second
		}
		c.http = &http.Client{
			Timeout: c.Timeout,
			Transport: &http.Transport{
				MaxIdleConns:        32,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     5 * time.Minute,
			},
		}
	})
}

func (c *Client) Health(ctx context.Context) error {
	c.init()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("sandbox unreachable at %s: %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sandbox health check returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// runRequest is what the sandbox service accepts.
type runRequest struct {
	Code    string `json:"code"`
	Request any    `json:"request"`
	// Whose model key an ask_model() call should spend. Sent beside the code
	// rather than read out of the request, so that code which rewrites its own
	// request cannot name somebody else's account.
	AgentID        int64   `json:"agent_id,omitempty"`
	TimeoutSeconds float64 `json:"timeout_seconds,omitempty"`
	// AsOf is the moment being decided, in nanoseconds, for a history callback.
	//
	// Beside the code for the same reason AgentID is: read out of the request,
	// an agent that rewrites its own bundle could claim a later "now" and be
	// served bars from its own future. Every backtest on the platform depends
	// on this number not coming from the thing being tested.
	AsOf     int64  `json:"as_of,omitempty"`
	Interval string `json:"interval,omitempty"`
}

// runResponse is what it returns. A failed decision is a 200 with ok=false:
// somebody's agent crashing is an ordinary outcome, and the reason is the
// useful part.
type runResponse struct {
	OK         bool             `json:"ok"`
	Decision   *agents.Decision `json:"decision"`
	Error      string           `json:"error"`
	ErrorKind  string           `json:"error_kind"`
	Stdout     string           `json:"stdout"`
	DurationMs float64          `json:"duration_ms"`
	TimedOut   bool             `json:"timed_out"`
}

// Run executes one decision and returns it, or a hold explaining why not.
//
// Never returns an error. The arena calls this in a tick loop, and a sandbox
// problem must cost the agent its turn rather than propagate.
func (c *Client) Run(ctx context.Context, agentID int64, code string, request any, budget time.Duration) agents.Decision {
	c.init()
	started := time.Now()

	payload := runRequest{Code: code, Request: request, AgentID: agentID}
	// Read the decision's own timestamp out of the bundle we are about to send,
	// so a history callback is anchored to the moment being decided rather than
	// to wall-clock now. Doing it here, before the code runs, is what stops the
	// code from influencing it.
	payload.AsOf, payload.Interval = decisionAnchor(request)
	if budget > 0 {
		payload.TimeoutSeconds = budget.Seconds()
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return agents.HoldDecision("could not encode the decision request: " + err.Error())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/run", bytes.NewReader(body))
	if err != nil {
		return agents.HoldDecision(err.Error())
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		// The sandbox itself is unreachable or too slow. Say so plainly: this
		// is our fault, not the author's, and the distinction matters when
		// they are looking at why their agent scored nothing.
		if errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
			return withLatency(agents.HoldDecision("the sandbox did not answer in time"), started)
		}
		return withLatency(agents.HoldDecision("the sandbox is unavailable: "+err.Error()), started)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes))
	if err != nil {
		return withLatency(agents.HoldDecision("reading the sandbox response failed: "+err.Error()), started)
	}
	if resp.StatusCode != http.StatusOK {
		return withLatency(agents.HoldDecision(fmt.Sprintf(
			"the sandbox returned HTTP %d: %s", resp.StatusCode, snippet(raw))), started)
	}

	var parsed runResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return withLatency(agents.HoldDecision("undecodable sandbox response: "+err.Error()), started)
	}

	if !parsed.OK || parsed.Decision == nil {
		reason := parsed.Error
		if reason == "" {
			reason = "the agent did not produce a decision"
		}
		return withLatency(agents.HoldDecision(reason), started)
	}

	decision := *parsed.Decision
	// Trust nothing about the shape. An empty action list from a sandbox that
	// claimed success is a sandbox saying something has gone wrong.
	if len(decision.Actions) == 0 {
		return withLatency(agents.HoldDecision("the agent returned no actions"), started)
	}
	decision.Reasoning.DecidedBy = "sandbox"
	decision.LatencyMs = float64(time.Since(started).Microseconds()) / 1000
	return decision
}

func withLatency(d agents.Decision, started time.Time) agents.Decision {
	d.LatencyMs = float64(time.Since(started).Microseconds()) / 1000
	return d
}

func isTimeout(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}

func snippet(raw []byte) string {
	const max = 300
	s := strings.TrimSpace(string(raw))
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// decisionAnchor extracts when a decision is being made, for the history
// callback.
//
// Tolerant by design: a request shape it does not recognise yields zero, and
// zero means the sandbox serves no history at all. Failing closed here costs an
// agent a lookup; failing open would let it read the future.
func decisionAnchor(request any) (int64, string) {
	raw, err := json.Marshal(request)
	if err != nil {
		return 0, ""
	}
	var bundle struct {
		Ts       int64  `json:"ts"`
		Interval string `json:"interval"`
	}
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return 0, ""
	}
	if bundle.Interval == "" {
		bundle.Interval = "1d"
	}
	return bundle.Ts, bundle.Interval
}
