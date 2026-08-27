// Package agents talks to the things that make trading decisions.
//
// Two kinds. Hosted agents run inside our own LangGraph service — the reference
// agents and, later, bring-your-own-prompt submissions. Webhook agents run on
// someone else's machine and are sent market state over HTTPS.
//
// Both are treated with the same suspicion: a bounded timeout, a bounded
// response size, and a failure policy that costs the agent its turn rather than
// the session. A competitor's slow or broken agent must not be able to stall
// the arena for everyone else.
package agents

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Decision is what an agent returns. Field names match the Python service and
// the Rust engine; schemas/fixtures/decision_response.json is the reference.
type Decision struct {
	Actions   []Action  `json:"actions"`
	Reasoning Reasoning `json:"reasoning"`
	LatencyMs float64   `json:"latency_ms"`
	Error     *string   `json:"error"`
}

type Action struct {
	Type       string   `json:"type"`
	Symbol     string   `json:"symbol,omitempty"`
	Side       string   `json:"side,omitempty"`
	Qty        float64  `json:"qty,omitempty"`
	OrderType  string   `json:"order_type,omitempty"`
	LimitPrice *float64 `json:"limit_price,omitempty"`
	TIF        string   `json:"tif,omitempty"`
	OrderID    uint64   `json:"order_id,omitempty"`
	Note       string   `json:"note,omitempty"`
	Tag        string   `json:"tag,omitempty"`
}

type Reasoning struct {
	Thesis      string          `json:"thesis"`
	Explanation string          `json:"explanation"`
	Confidence  float64         `json:"confidence"`
	Signals     json.RawMessage `json:"signals"`
	DecidedBy   string          `json:"decided_by"`
	UsedLLM     bool            `json:"used_llm"`
	Model       string          `json:"model"`
}

// Sign produces the value of the X-Arena-Signature header.
//
// HMAC-SHA256 over the timestamp, a literal ".", and the request body exactly
// as it goes on the wire. Exported and named because agent authors have to
// reproduce it in whatever language they host in, and a scheme described in
// prose drifts from the code that implements it — schemas/fixtures/webhook_signature.json
// pins this one, and the Python and TypeScript starters are checked against it.
//
// The body is signed as raw bytes rather than as a parsed object: a receiver
// that re-serialises the JSON before checking will reorder keys or change
// spacing, and no signature will ever match.
func Sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// Client asks an agent for a decision.
type Client interface {
	Decide(ctx context.Context, request any) Decision
	Describe() string
}

// HoldDecision is what the platform substitutes when an agent fails.
func HoldDecision(reason string) Decision {
	return Decision{
		Actions: []Action{{Type: "hold"}},
		Reasoning: Reasoning{
			Thesis:      "no action",
			Explanation: reason,
			DecidedBy:   "platform",
		},
	}
}

// Hosted calls the local LangGraph service.
type Hosted struct {
	BaseURL string
	Timeout time.Duration
	Log     *slog.Logger
	client  *http.Client
	once    sync.Once
}

func NewHosted(baseURL string, timeout time.Duration, log *slog.Logger) *Hosted {
	return &Hosted{BaseURL: baseURL, Timeout: timeout, Log: log}
}

func (h *Hosted) Describe() string { return "hosted:" + h.BaseURL }

func (h *Hosted) init() {
	h.once.Do(func() {
		h.client = &http.Client{
			Timeout: h.Timeout,
			// Keep connections warm: the arena makes one request per agent per
			// tick, forever, and a fresh TCP+TLS handshake each time would show
			// up directly in the latency the UI displays.
			Transport: &http.Transport{
				MaxIdleConns:        32,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     5 * time.Minute,
			},
		}
	})
}

func (h *Hosted) Health(ctx context.Context) error {
	h.init()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.BaseURL+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return fmt.Errorf("agent service unreachable at %s: %w", h.BaseURL, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("agent service health check returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (h *Hosted) Decide(ctx context.Context, request any) Decision {
	h.init()
	started := time.Now()

	body, err := json.Marshal(request)
	if err != nil {
		return HoldDecision("could not encode the decision request: " + err.Error())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.BaseURL+"/decide", bytes.NewReader(body))
	if err != nil {
		return HoldDecision(err.Error())
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := h.client.Do(req)
	if err != nil {
		return withLatency(HoldDecision("agent service call failed: "+err.Error()), started)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return withLatency(HoldDecision("reading the agent response failed: "+err.Error()), started)
	}
	if resp.StatusCode != http.StatusOK {
		// Include the body: a bare status code across a language boundary says
		// nothing about which field the other side disliked.
		return withLatency(HoldDecision(fmt.Sprintf(
			"agent service returned HTTP %d: %s", resp.StatusCode, truncate(string(raw), 300))), started)
	}

	var decision Decision
	if err := json.Unmarshal(raw, &decision); err != nil {
		return withLatency(HoldDecision("undecodable agent response: "+err.Error()), started)
	}
	// Time it ourselves. In a live arena the transport delay is time during
	// which the market moved, and the agent's self-report excludes it.
	decision.LatencyMs = float64(time.Since(started).Microseconds()) / 1000
	return decision
}

// Webhook calls an agent hosted by someone else.
type Webhook struct {
	URL string
	// Shared secret used to sign the payload, so the receiver can verify the
	// request really came from the arena.
	Secret  string
	Timeout time.Duration
	Log     *slog.Logger
	client  *http.Client
	once    sync.Once
}

func NewWebhook(url, secret string, timeout time.Duration, log *slog.Logger) *Webhook {
	return &Webhook{URL: url, Secret: secret, Timeout: timeout, Log: log}
}

func (w *Webhook) Describe() string { return "webhook:" + w.URL }

func (w *Webhook) init() {
	w.once.Do(func() {
		w.client = &http.Client{
			Timeout: w.Timeout,
			// Never follow a redirect. A third-party URL that redirects is
			// either misconfigured or trying to point us somewhere we did not
			// agree to send data.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				DialContext: guardedDial,
				// One connection per agent, closed promptly: these are
				// third-party endpoints called once every tick, not a service
				// worth pooling against.
				MaxIdleConnsPerHost:   1,
				IdleConnTimeout:       60 * time.Second,
				TLSHandshakeTimeout:   5 * time.Second,
				ResponseHeaderTimeout: w.Timeout,
			},
		}
	})
}

// guardedDial refuses to connect to a private address.
//
// Registration already rejects private *literals*, but a public hostname can
// resolve to 127.0.0.1 or a metadata endpoint — that is DNS rebinding, and it
// turns "call this agent" into a read of the platform's own internal network.
// Checking the resolved address at connect time is the only place that closes
// it, because the resolution can change between registration and any given call.
func guardedDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	var lastErr error = fmt.Errorf("no permitted address for %s", host)
	for _, ip := range ips {
		if isBlockedIP(ip.IP) {
			lastErr = fmt.Errorf("%s resolves to a private address (%s), which is not permitted", host, ip.IP)
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err != nil {
			lastErr = err
			continue
		}
		return conn, nil
	}
	return nil, lastErr
}

func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.String() == "169.254.169.254"
}

func (w *Webhook) Decide(ctx context.Context, request any) Decision {
	w.init()
	started := time.Now()

	body, err := json.Marshal(request)
	if err != nil {
		return HoldDecision("could not encode the decision request")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return HoldDecision("invalid webhook URL: " + err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "agent-trading-arena/0.1")

	// Sign timestamp + body so a receiver can reject both forged requests and
	// replayed ones.
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("X-Arena-Timestamp", timestamp)
	req.Header.Set("X-Arena-Signature", Sign(w.Secret, timestamp, body))

	resp, err := w.client.Do(req)
	if err != nil {
		return withLatency(HoldDecision("webhook call failed: "+err.Error()), started)
	}
	defer resp.Body.Close()

	// Cap the response hard. A third party controls this body, and an agent
	// that streams gigabytes should cost itself its turn, not our memory.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return withLatency(HoldDecision("reading the webhook response failed"), started)
	}
	if resp.StatusCode != http.StatusOK {
		return withLatency(HoldDecision(fmt.Sprintf("webhook returned HTTP %d", resp.StatusCode)), started)
	}

	var decision Decision
	if err := json.Unmarshal(raw, &decision); err != nil {
		return withLatency(HoldDecision("undecodable webhook response: "+err.Error()), started)
	}
	decision.LatencyMs = float64(time.Since(started).Microseconds()) / 1000
	return decision
}

func withLatency(d Decision, started time.Time) Decision {
	d.LatencyMs = float64(time.Since(started).Microseconds()) / 1000
	if d.Error == nil && d.Reasoning.DecidedBy == "platform" {
		msg := d.Reasoning.Explanation
		d.Error = &msg
	}
	return d
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
