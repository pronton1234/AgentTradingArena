package llmbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Provider is one model vendor.
type Provider string

const (
	Anthropic Provider = "anthropic"
	OpenAI    Provider = "openai"
	Google    Provider = "google"
	// Compatible is anything speaking OpenAI's chat-completions API at a URL
	// the user supplies: vLLM, Together, Groq, OpenRouter, a local server. One
	// integration covers all of them, and users are not waiting on us to add
	// their vendor.
	Compatible Provider = "openai-compatible"
)

var providers = map[Provider]bool{Anthropic: true, OpenAI: true, Google: true, Compatible: true}

// Vendor endpoints, as variables so tests can point them at a stub.
//
// A test that cannot reach the real request-building code is a test of the
// standard library. These exist so the assertions below — that a key travels in
// a header and never in a URL — are made against the code that actually ships.
var (
	anthropicBaseURL = "https://api.anthropic.com/v1"
	openAIBaseURL    = "https://api.openai.com/v1"
	googleBaseURL    = "https://generativelanguage.googleapis.com/v1beta"
)

func ValidProvider(p Provider) bool { return providers[p] }

// MaxOutputTokens caps a single brokered call.
//
// This is the user's money. A bug in someone's prompt loop should cost them a
// few cents, not a few hundred dollars, and an agent has a decision to make
// rather than an essay to write.
const MaxOutputTokens = 1024

// ErrNoKey means the user has not registered a key for this provider.
var ErrNoKey = errors.New("no model key is registered for this agent")

// Call is one brokered request.
type Call struct {
	Provider  Provider
	Model     string
	Prompt    string
	MaxTokens int
	// BaseURL is only meaningful for Compatible.
	BaseURL string
	apiKey  string
}

// Complete asks the provider and returns only the text.
//
// Only the text: not the raw response, not headers, not usage objects that some
// vendors decorate with account details. The sandbox gets the answer to its
// question and learns nothing else about the account paying for it.
func Complete(ctx context.Context, client *http.Client, call Call) (string, error) {
	if call.MaxTokens <= 0 || call.MaxTokens > MaxOutputTokens {
		call.MaxTokens = MaxOutputTokens
	}
	if strings.TrimSpace(call.Prompt) == "" {
		return "", errors.New("there is no prompt to send")
	}
	if call.apiKey == "" {
		return "", ErrNoKey
	}

	switch call.Provider {
	case Anthropic:
		return completeAnthropic(ctx, client, call)
	case OpenAI:
		return completeOpenAICompatible(ctx, client, call, openAIBaseURL)
	case Compatible:
		base := strings.TrimRight(call.BaseURL, "/")
		if base == "" {
			return "", errors.New("an OpenAI-compatible provider needs a base URL")
		}
		return completeOpenAICompatible(ctx, client, call, base)
	case Google:
		return completeGoogle(ctx, client, call)
	default:
		return "", fmt.Errorf("unknown provider %q", call.Provider)
	}
}

func completeAnthropic(ctx context.Context, client *http.Client, call Call) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"model":      call.Model,
		"max_tokens": call.MaxTokens,
		"messages":   []map[string]string{{"role": "user", "content": call.Prompt}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		anthropicBaseURL+"/messages", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-api-key", call.apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	raw, err := send(client, req)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("the provider returned something unreadable: %w", err)
	}
	var out strings.Builder
	for _, block := range parsed.Content {
		if block.Type == "text" {
			out.WriteString(block.Text)
		}
	}
	return out.String(), nil
}

func completeOpenAICompatible(ctx context.Context, client *http.Client, call Call, base string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"model":                 call.Model,
		"max_completion_tokens": call.MaxTokens,
		"messages":              []map[string]string{{"role": "user", "content": call.Prompt}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("authorization", "Bearer "+call.apiKey)

	raw, err := send(client, req)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("the provider returned something unreadable: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", nil
	}
	return parsed.Choices[0].Message.Content, nil
}

func completeGoogle(ctx context.Context, client *http.Client, call Call) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"contents": []map[string]any{
			{"parts": []map[string]string{{"text": call.Prompt}}},
		},
		"generationConfig": map[string]any{"maxOutputTokens": call.MaxTokens},
	})
	// The key goes in a header rather than the query string: URLs end up in
	// access logs, proxy logs and error messages, and a key in one of those is
	// a key that has leaked.
	url := fmt.Sprintf("%s/models/%s:generateContent", googleBaseURL, call.Model)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-goog-api-key", call.apiKey)

	raw, err := send(client, req)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("the provider returned something unreadable: %w", err)
	}
	var out strings.Builder
	for _, c := range parsed.Candidates {
		for _, p := range c.Content.Parts {
			out.WriteString(p.Text)
		}
	}
	return out.String(), nil
}

// maxProviderResponse bounds what we read back from a vendor.
const maxProviderResponse = 2 << 20

func send(client *http.Client, req *http.Request) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the model provider could not be reached: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderResponse))
	if err != nil {
		return nil, fmt.Errorf("reading the provider's answer failed: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		// The provider's own message is genuinely useful — "your credit balance
		// is too low", "this model does not exist" — and none of it contains
		// the key, which was sent in a header we do not echo.
		return nil, fmt.Errorf("the model provider returned HTTP %d: %s",
			resp.StatusCode, snippet(raw))
	}
	return raw, nil
}

func snippet(raw []byte) string {
	const max = 300
	s := strings.TrimSpace(string(raw))
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}
