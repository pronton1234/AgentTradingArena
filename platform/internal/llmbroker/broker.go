package llmbroker

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Store is what the broker needs from storage.
type Store interface {
	// ModelKeyForAgent returns the encrypted key registered for an agent's
	// owner, with the provider and any custom base URL.
	ModelKeyForAgent(ctx context.Context, agentID int64) (provider, ciphertext, baseURL, model string, err error)
}

// Broker answers ask_model() calls coming back from sandboxed agents.
type Broker struct {
	Store  Store
	Box    *SecretBox
	Log    *slog.Logger
	Client *http.Client

	// PerAgentPerMinute caps how often one agent may call a model.
	//
	// This is the user's money and our reputation with the provider. An agent
	// in a loop should hit a limit, not a bill.
	PerAgentPerMinute int

	mu    sync.Mutex
	calls map[int64][]time.Time
}

func New(store Store, box *SecretBox, log *slog.Logger) *Broker {
	return &Broker{
		Store:             store,
		Box:               box,
		Log:               log,
		Client:            &http.Client{Timeout: 30 * time.Second},
		PerAgentPerMinute: 20,
		calls:             map[int64][]time.Time{},
	}
}

var ErrRateLimited = errors.New("this agent has made too many model calls in the last minute")

// Ask is the whole brokered path: look up whose key, decrypt it, spend it,
// return the text.
func (b *Broker) Ask(ctx context.Context, agentID int64, prompt string, maxTokens int) (string, error) {
	if b.Box == nil {
		return "", ErrNoMasterKey
	}
	if !b.allow(agentID) {
		return "", ErrRateLimited
	}

	provider, ciphertext, baseURL, model, err := b.Store.ModelKeyForAgent(ctx, agentID)
	if err != nil {
		return "", err
	}
	if ciphertext == "" {
		return "", ErrNoKey
	}

	key, err := b.Box.Open(ciphertext)
	if err != nil {
		// Almost always a rotated master, and unfixable by the user without
		// being told what happened.
		b.Log.Error("a stored model key could not be decrypted", "agent", agentID)
		return "", errors.New("the stored key could not be read; please register it again")
	}

	text, err := Complete(ctx, b.Client, Call{
		Provider:  Provider(provider),
		Model:     model,
		Prompt:    prompt,
		MaxTokens: maxTokens,
		BaseURL:   baseURL,
		apiKey:    key,
	})
	if err != nil {
		// Log the failure, never the key, and never the prompt — a prompt can
		// carry a user's strategy, which is the one thing they would mind us
		// keeping.
		b.Log.Warn("a brokered model call failed",
			"agent", agentID, "provider", provider, "err", redactKey(err.Error(), key))
		return "", err
	}
	return text, nil
}

// allow is a per-agent sliding window.
func (b *Broker) allow(agentID int64) bool {
	if b.PerAgentPerMinute <= 0 {
		return true
	}
	cutoff := time.Now().Add(-time.Minute)

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls == nil {
		b.calls = map[int64][]time.Time{}
	}
	kept := b.calls[agentID][:0]
	for _, at := range b.calls[agentID] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= b.PerAgentPerMinute {
		b.calls[agentID] = kept
		return false
	}
	b.calls[agentID] = append(kept, time.Now())
	return true
}

// redactKey is a last line of defence for logs.
//
// Nothing here is supposed to contain the key — it travels in a header that is
// never echoed — but a provider that reflects a request back in an error
// message would otherwise put it in our logs forever, and log retention makes
// that permanent.
func redactKey(message, key string) string {
	if key == "" {
		return message
	}
	return strings.ReplaceAll(message, key, "[redacted]")
}
