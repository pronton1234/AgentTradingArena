package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/llmbroker"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Model-key management, and the endpoint sandboxed agents call back on.
//
// The two are deliberately different shapes. Registering a key is a signed-in
// user acting on their own account. Answering ask_model() is a request from the
// sandbox, which is a machine on a private network and is not trusted with
// anything beyond "this agent asked a question".

func (s *Server) registerLLMRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me/model-keys", s.listModelKeys)
	mux.HandleFunc("POST /api/me/model-keys", s.putModelKey)
	mux.HandleFunc("DELETE /api/me/model-keys/{provider}", s.deleteModelKey)

	// Called by the sandbox runner, never by a browser.
	mux.HandleFunc("POST /internal/llm/complete", s.brokerComplete)
}

type modelKeyRequest struct {
	Provider string `json:"provider"`
	Key      string `json:"key"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
}

func (s *Server) listModelKeys(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	keys, err := s.Store.ListModelKeys(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if keys == nil {
		keys = []model.ModelKey{}
	}
	// ModelKey has json:"-" on the ciphertext, so this cannot return a key even
	// if the query above one day starts selecting one.
	writeJSON(w, http.StatusOK, keys)
}

func (s *Server) putModelKey(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if s.SecretBox == nil {
		writeError(w, http.StatusNotImplemented,
			"this deployment cannot store model keys because it has no encryption key configured")
		return
	}

	var body modelKeyRequest
	if decodeJSON(w, r, &body) != nil {
		return
	}
	body.Key = strings.TrimSpace(body.Key)
	provider := llmbroker.Provider(strings.TrimSpace(body.Provider))

	if !llmbroker.ValidProvider(provider) {
		writeError(w, http.StatusBadRequest, "that is not a provider we can call")
		return
	}
	if body.Key == "" {
		writeError(w, http.StatusBadRequest, "the key is empty")
		return
	}
	if provider == llmbroker.Compatible && strings.TrimSpace(body.BaseURL) == "" {
		writeError(w, http.StatusBadRequest, "an OpenAI-compatible provider needs a base URL")
		return
	}

	sealed, err := s.SecretBox.Seal(body.Key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the key could not be stored")
		return
	}

	stored := model.ModelKey{
		UserID:      user.ID,
		Provider:    string(provider),
		Ciphertext:  sealed,
		Fingerprint: llmbroker.Fingerprint(body.Key),
		Hint:        llmbroker.Redact(body.Key),
		BaseURL:     strings.TrimSpace(body.BaseURL),
		Model:       strings.TrimSpace(body.Model),
		CreatedAt:   time.Now().UTC(),
	}
	if err := s.Store.PutModelKey(r.Context(), stored); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The response describes the key without containing it. There is no
	// endpoint anywhere that returns one: once registered, the only thing that
	// can read it is the broker.
	writeJSON(w, http.StatusCreated, stored)
}

func (s *Server) deleteModelKey(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	provider := r.PathValue("provider")
	if err := s.Store.DeleteModelKey(r.Context(), user.ID, provider); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": provider})
}

// --- the brokered call -----------------------------------------------------

type completeRequest struct {
	SessionID string `json:"session_id"`
	AgentID   int64  `json:"agent_id"`
	Prompt    string `json:"prompt"`
	MaxTokens int    `json:"max_tokens"`
}

// brokerComplete answers an ask_model() call from inside the sandbox.
//
// It returns only the text. Never the provider's response object, never usage
// or account metadata, and under no circumstances the key — the point of the
// whole arrangement is that agent code cannot learn anything about the account
// paying for its answers.
func (s *Server) brokerComplete(w http.ResponseWriter, r *http.Request) {
	if s.Broker == nil {
		writeError(w, http.StatusNotImplemented, "model brokering is not enabled here")
		return
	}
	if !s.fromSandbox(r) {
		// This endpoint spends users' money on behalf of agents identified only
		// by a number in the request body. It must not be reachable from a
		// browser, where anyone could ask it to spend someone else's.
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	var body completeRequest
	if decodeJSON(w, r, &body) != nil {
		return
	}
	if body.AgentID == 0 || strings.TrimSpace(body.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "an agent id and a prompt are required")
		return
	}

	ctx, cancel := contextWithTimeout(r, 45*time.Second)
	defer cancel()

	text, err := s.Broker.Ask(ctx, body.AgentID, body.Prompt, body.MaxTokens)
	if err != nil {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, llmbroker.ErrNoKey):
			status = http.StatusPreconditionRequired
		case errors.Is(err, llmbroker.ErrRateLimited):
			status = http.StatusTooManyRequests
		}
		// ask_model() is documented to return "" on any failure, so this status
		// is for our logs and dashboards; the agent sees an empty string either
		// way and is expected to cope.
		writeJSON(w, status, map[string]any{"text": "", "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": text})
}

// fromSandbox reports whether a request came from the sandbox runner.
//
// A shared secret rather than an IP check. The sandbox VM's address is a
// deployment detail that changes when the instance is replaced, and a rule
// nobody remembers to update becomes a rule someone disables.
func (s *Server) fromSandbox(r *http.Request) bool {
	if s.SandboxToken == "" {
		// Unset means the internal route is closed rather than open. Failing
		// shut is the only safe default for an endpoint that spends money.
		return false
	}
	presented := r.Header.Get("X-Arena-Sandbox-Token")
	return presented != "" && constantTimeEqual(presented, s.SandboxToken)
}

// constantTimeEqual compares two secrets without leaking their contents through
// how long the comparison took.
func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// contextWithTimeout bounds a handler's own outbound work.
func contextWithTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
