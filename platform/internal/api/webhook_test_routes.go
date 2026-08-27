package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/agents"
)

// "Test my webhook".
//
// Someone hosting their own agent has one hard problem: the first time the
// arena calls them, it happens on a schedule they do not control, and if it
// goes wrong all they get is a hold in a feed. This sends the same request the
// arena sends — same headers, same signature, same fixture bundle — and hands
// back everything that came out, including the failures.
//
// It is a debugging tool, so it says what went wrong rather than only that
// something did.

func (s *Server) registerWebhookTestRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/webhooks/test", s.testWebhook)
	mux.HandleFunc("GET /api/contract/decision-request", s.decisionRequestFixture)
	mux.HandleFunc("GET /api/contract/signature", s.signatureFixture)
}

type webhookTestRequest struct {
	URL string `json:"url"`
	// The API key of the agent this URL belongs to. Used to derive the signing
	// secret, so the test signs exactly as the real call will.
	APIKey string `json:"api_key"`
}

type webhookTestResult struct {
	OK bool `json:"ok"`
	// What we sent, so the author can compare it against what they received.
	Sent struct {
		URL       string `json:"url"`
		Timestamp string `json:"timestamp"`
		Signature string `json:"signature"`
		BodyBytes int    `json:"body_bytes"`
	} `json:"sent"`
	StatusCode int     `json:"status_code,omitempty"`
	LatencyMs  float64 `json:"latency_ms"`
	// The decision as the arena understood it, and the raw body it came from.
	Decision *agents.Decision `json:"decision,omitempty"`
	Raw      string           `json:"raw,omitempty"`
	Problem  string           `json:"problem,omitempty"`
	// What to do about it, in a sentence.
	Hint string `json:"hint,omitempty"`
}

func (s *Server) testWebhook(w http.ResponseWriter, r *http.Request) {
	var body webhookTestRequest
	if decodeJSON(w, r, &body) != nil {
		return
	}
	body.URL = strings.TrimSpace(body.URL)

	if err := validateWebhookURL(body.URL); err != nil {
		writeJSON(w, http.StatusOK, failed(body.URL, err.Error(),
			"The arena only calls public https addresses. To test a server on your "+
				"laptop, put it behind a tunnel such as ngrok or cloudflared."))
		return
	}
	if strings.TrimSpace(body.APIKey) == "" {
		writeJSON(w, http.StatusOK, failed(body.URL, "no API key was supplied",
			"Paste the key the arena gave you when you registered the agent. It is "+
				"what the signature is derived from, so without it this test would "+
				"prove nothing."))
		return
	}

	bundle, err := s.fixtureBundle()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the fixture bundle is unavailable")
		return
	}

	// The secret is the hash of the key, exactly as the arena stores it.
	secret := HashAPIKey(body.APIKey)
	client := agents.NewWebhook(body.URL, secret, 10*time.Second, s.Log)

	started := time.Now()
	decision := client.Decide(r.Context(), bundle)
	latency := float64(time.Since(started).Microseconds()) / 1000

	result := webhookTestResult{LatencyMs: latency}
	result.Sent.URL = body.URL
	result.Sent.BodyBytes = len(bundle)

	// A platform-substituted hold means the call failed. The agent's own hold
	// is a decision, and DecidedBy tells them apart.
	if decision.Reasoning.DecidedBy == "platform" {
		result.Problem = decision.Reasoning.Explanation
		result.Hint = hintFor(decision.Reasoning.Explanation)
		writeJSON(w, http.StatusOK, result)
		return
	}

	result.OK = true
	result.Decision = &decision
	result.StatusCode = http.StatusOK
	if len(decision.Actions) == 0 {
		result.Hint = "It answered, but with no actions at all. That is legal and " +
			"means the agent does nothing this tick; if you meant to trade, check " +
			"that your handler returns an `actions` list."
	}
	writeJSON(w, http.StatusOK, result)
}

func failed(url, problem, hint string) webhookTestResult {
	var out webhookTestResult
	out.Sent.URL = url
	out.Problem = problem
	out.Hint = hint
	return out
}

// hintFor turns a transport failure into the sentence that would have helped.
//
// The arena's own error strings are accurate and unhelpful to somebody seeing
// them for the first time: "webhook returned HTTP 401" is the symptom, and the
// cause is almost always one of four things.
func hintFor(problem string) string {
	lower := strings.ToLower(problem)
	switch {
	case strings.Contains(lower, "401"), strings.Contains(lower, "403"):
		return "Your server refused the signature. Check that you derive the secret " +
			"as sha256(api_key) in hex, and that you sign the raw request body " +
			"rather than a re-serialised copy of the JSON."
	case strings.Contains(lower, "404"):
		return "Nothing is listening at that path. The arena posts to the exact URL " +
			"you registered, so make sure it includes the route your handler is on."
	case strings.Contains(lower, "405"):
		return "Your server refused the method. The arena always sends POST."
	case strings.Contains(lower, "500"), strings.Contains(lower, "502"),
		strings.Contains(lower, "503"):
		return "Your handler raised an error. Return a 200 with an `error` field " +
			"instead — that costs you the tick, where a 500 three times in a row " +
			"costs you your place in the arena."
	case strings.Contains(lower, "timeout"), strings.Contains(lower, "deadline"),
		strings.Contains(lower, "timed out"):
		return "It did not answer in time. The arena waits five seconds in the live " +
			"arena; if your strategy needs longer, do the slow part between ticks " +
			"and keep the handler quick."
	case strings.Contains(lower, "undecodable"), strings.Contains(lower, "decode"):
		return "It answered, but not with a decision the arena could read. Compare " +
			"your response against schemas/fixtures/decision_response.json."
	case strings.Contains(lower, "connection refused"), strings.Contains(lower, "no such host"),
		strings.Contains(lower, "dial"):
		return "Nothing answered at that address. If the server is on your laptop it " +
			"needs a public tunnel; the arena cannot reach a private network."
	default:
		return "The call did not complete. The exact error is above."
	}
}

// fixtureBundle is the same decision request every language validates against.
func (s *Server) fixtureBundle() (json.RawMessage, error) {
	raw, err := os.ReadFile(s.fixturePath("decision_request.json"))
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

func (s *Server) fixturePath(name string) string {
	root := s.RepoRoot
	if root == "" {
		root = "."
	}
	return filepath.Join(root, "schemas", "fixtures", name)
}

// decisionRequestFixture serves the contract the docs are generated from.
//
// Served rather than duplicated into the frontend: the page that documents the
// shape reads the same file every language validates against, so the two
// cannot drift.
func (s *Server) decisionRequestFixture(w http.ResponseWriter, r *http.Request) {
	s.serveFixture(w, "decision_request.json")
}

func (s *Server) signatureFixture(w http.ResponseWriter, r *http.Request) {
	s.serveFixture(w, "webhook_signature.json")
}

func (s *Server) serveFixture(w http.ResponseWriter, name string) {
	raw, err := os.ReadFile(s.fixturePath(name))
	if err != nil {
		writeError(w, http.StatusNotFound, "that contract fixture is not available here")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	w.Write(raw)
}
