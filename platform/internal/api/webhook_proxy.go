package api

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/agents"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Signing proxy for webhook agents in backtests and duels.
//
// The engine speaks one protocol to every agent: POST a decision request to
// {endpoint}/decide, read a decision back. It has no idea what a webhook is,
// and it must not — signing needs the agent's secret, which lives in this
// database and has no business being handed to a subprocess.
//
// So a webhook agent's endpoint points here. This looks up whose agent it is,
// signs with their secret, forwards through the same guarded client the live
// arena uses, and hands the answer back in the shape the engine expects.
//
// Without it a webhook agent in a duel is posted to {webhook_url}/decide with
// no signature at all — which every correctly written starter refuses, so the
// agent forfeits after three strikes for doing exactly the right thing.

func (s *Server) registerWebhookProxyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/webhook/{id}/decide", s.proxyWebhookDecision)
	// The engine health-checks an endpoint before it uses it.
	mux.HandleFunc("GET /internal/webhook/{id}/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
}

// webhookProxyTimeout is longer than the live arena's five seconds.
//
// A duel is 250 decisions run as fast as they can go, so a webhook that is
// merely slow should cost its owner time rather than the match. The engine's
// own timeout still bounds the whole thing.
const webhookProxyTimeout = 12 * time.Second

func (s *Server) proxyWebhookDecision(w http.ResponseWriter, r *http.Request) {
	if !s.fromSandbox(r) && !s.fromEngine(r) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "no such agent")
		return
	}
	agent, err := s.Store.GetAgent(r.Context(), id)
	if err != nil || agent == nil || agent.Kind != model.KindWebhook || agent.WebhookURL == "" {
		writeError(w, http.StatusNotFound, "no such webhook agent")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read the decision request")
		return
	}
	var request any
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, "the decision request is not JSON")
		return
	}

	// The same client the live arena uses: it signs, refuses redirects, blocks
	// private addresses at dial time, and caps the response.
	client := agents.NewWebhook(agent.WebhookURL, agent.OwnerKeyHash, webhookProxyTimeout, s.Log)
	decision := client.Decide(r.Context(), request)

	// Returned as a decision either way. A failure is reported through the
	// contract's own `error` field, which is what the engine counts strikes
	// on — a non-2xx here would be the proxy failing, not the agent.
	writeJSON(w, http.StatusOK, decision)
}

// fromEngine reports whether the caller is our own engine subprocess.
//
// The engine runs on this machine and is started by us, so a loopback source
// is the honest check. It is deliberately narrow: this endpoint makes the
// platform issue signed requests to a third party, and that is not something a
// browser should be able to ask for.
func (s *Server) fromEngine(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
