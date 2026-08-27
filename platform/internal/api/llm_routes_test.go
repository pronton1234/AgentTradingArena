package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pronton1234/agent-trading-arena/platform/internal/llmbroker"
)

const testMaster = "a-test-master-secret-value"

func llmHarness(t *testing.T) (*authoringHarness, *llmbroker.SecretBox) {
	t.Helper()
	h := newAuthoringHarness(t)
	box, err := llmbroker.NewSecretBox(testMaster)
	if err != nil {
		t.Fatal(err)
	}
	// Rebuild the server with brokering enabled.
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := &Server{
		Store:        h.store,
		Log:          log,
		Auth:         h.auth,
		SecretBox:    box,
		Broker:       llmbroker.New(h.store, box, log),
		SandboxToken: "the-sandbox-secret",
		Version:      "test",
	}
	srv := httptest.NewServer(api.Routes())
	t.Cleanup(srv.Close)
	h.server = srv
	return h, box
}

func TestRegisteringAKeyNeverReturnsIt(t *testing.T) {
	h, _ := llmHarness(t)
	client := h.signIn("keys@example.com")

	resp, body := h.do(client, "POST", "/api/me/model-keys", map[string]any{
		"provider": "anthropic", "key": "sk-ant-super-secret-9abc", "model": "claude-x",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status %d: %v", resp.StatusCode, body["error"])
	}

	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "sk-ant-super-secret") {
		t.Fatalf("the key came back in the response: %s", raw)
	}
	if body["hint"] != "…9abc" {
		t.Fatalf("hint = %v", body["hint"])
	}
	if body["fingerprint"] == "" || body["fingerprint"] == nil {
		t.Fatal("no fingerprint")
	}
}

func TestListingKeysNeverReturnsThem(t *testing.T) {
	h, _ := llmHarness(t)
	client := h.signIn("list@example.com")
	h.do(client, "POST", "/api/me/model-keys",
		map[string]any{"provider": "openai", "key": "sk-openai-secret-1234"})

	req, _ := http.NewRequest("GET", h.server.URL+"/api/me/model-keys", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	if strings.Contains(string(raw), "sk-openai-secret") {
		t.Fatalf("a key leaked through the listing: %s", raw)
	}
	if !strings.Contains(string(raw), "1234") {
		t.Fatalf("the hint is missing, so the user cannot tell which key it is: %s", raw)
	}
}

func TestRegisteringAKeyRequiresAnAccount(t *testing.T) {
	h, _ := llmHarness(t)
	resp, _ := h.do(nil, "POST", "/api/me/model-keys",
		map[string]any{"provider": "openai", "key": "sk-anonymous"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
}

func TestAnUnknownProviderIsRefused(t *testing.T) {
	h, _ := llmHarness(t)
	client := h.signIn("bad@example.com")
	resp, _ := h.do(client, "POST", "/api/me/model-keys",
		map[string]any{"provider": "pigeon-post", "key": "sk-x"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
}

func TestACompatibleProviderNeedsItsBaseURL(t *testing.T) {
	h, _ := llmHarness(t)
	client := h.signIn("compat@example.com")
	resp, _ := h.do(client, "POST", "/api/me/model-keys",
		map[string]any{"provider": "openai-compatible", "key": "sk-x"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
}

// --- the internal broker route --------------------------------------------

func TestTheBrokerRouteIsInvisibleWithoutTheSandboxToken(t *testing.T) {
	// It spends users' money on behalf of an agent named only by a number in
	// the body. From a browser it must not exist.
	h, _ := llmHarness(t)
	client := h.signIn("someone@example.com")

	for _, c := range []*http.Client{nil, client} {
		resp, _ := h.do(c, "POST", "/internal/llm/complete",
			map[string]any{"agent_id": 1, "prompt": "spend their money"})
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status %d, want 404", resp.StatusCode)
		}
	}
}

func TestAWrongSandboxTokenIsAlsoInvisible(t *testing.T) {
	h, _ := llmHarness(t)
	req, _ := http.NewRequest("POST", h.server.URL+"/internal/llm/complete",
		strings.NewReader(`{"agent_id":1,"prompt":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Arena-Sandbox-Token", "not-the-secret")

	resp, err := h.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d, want 404", resp.StatusCode)
	}
}

func TestAnAgentWithNoKeyGetsAnEmptyStringNotACrash(t *testing.T) {
	// ask_model() is documented to return "" on any failure. The status code is
	// for our dashboards; the agent has to cope either way.
	h, _ := llmHarness(t)
	req, _ := http.NewRequest("POST", h.server.URL+"/internal/llm/complete",
		strings.NewReader(`{"agent_id":9999,"prompt":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Arena-Sandbox-Token", "the-sandbox-secret")

	resp, err := h.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if body["text"] != "" {
		t.Fatalf("text = %v", body["text"])
	}
	if body["error"] == nil {
		t.Fatal("no reason given for our logs")
	}
}

func TestABrokerRequestNeedsAnAgentAndAPrompt(t *testing.T) {
	h, _ := llmHarness(t)
	for _, payload := range []string{`{"prompt":"hi"}`, `{"agent_id":1}`, `{"agent_id":1,"prompt":"  "}`} {
		req, _ := http.NewRequest("POST", h.server.URL+"/internal/llm/complete", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Arena-Sandbox-Token", "the-sandbox-secret")
		resp, err := h.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s -> status %d, want 400", payload, resp.StatusCode)
		}
	}
}

func TestADeploymentWithNoEncryptionKeyRefusesToStoreOne(t *testing.T) {
	// Better to say so than to store a key in the clear.
	h := newAuthoringHarness(t)
	client := h.signIn("nokms@example.com")
	resp, _ := h.do(client, "POST", "/api/me/model-keys",
		map[string]any{"provider": "openai", "key": "sk-x"})
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("status %d, want 501", resp.StatusCode)
	}
}
