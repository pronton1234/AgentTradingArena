package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pronton1234/agent-trading-arena/platform/internal/auth"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

// authoringHarness gives a server with accounts enabled and two signed-in
// users, so ownership can actually be tested rather than assumed.
type authoringHarness struct {
	t      *testing.T
	server *httptest.Server
	store  *store.SQLite
	mailer *capturingMailer
	// Kept so a test can stand the server back up with more enabled — the
	// sign-in service holds rate-limiting state that must not be rebuilt.
	auth *auth.Service
}

// capturingMailer keeps the sign-in link instead of sending it, so tests can
// walk the real magic-link flow rather than forging a session.
type capturingMailer struct {
	mu    sync.Mutex
	links map[string]string
}

func (m *capturingMailer) Send(_ context.Context, to, _, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.links == nil {
		m.links = map[string]string{}
	}
	for _, field := range strings.Fields(body) {
		if strings.Contains(field, "/api/auth/callback?token=") {
			m.links[to] = field
		}
	}
	return nil
}

func (m *capturingMailer) tokenFor(to string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	link := m.links[strings.ToLower(to)]
	if i := strings.Index(link, "token="); i >= 0 {
		return link[i+len("token="):]
	}
	return ""
}

func newAuthoringHarness(t *testing.T) *authoringHarness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "authoring.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mailer := &capturingMailer{}
	api := &Server{
		Store:   st,
		Log:     log,
		Auth:    auth.New(st, mailer, "http://test", log),
		Version: "test",
	}
	srv := httptest.NewServer(api.Routes())
	t.Cleanup(srv.Close)
	return &authoringHarness{t: t, server: srv, store: st, mailer: mailer, auth: api.Auth}
}

// signIn walks the real magic-link flow and returns a cookie-bearing client.
//
// Forging a session row would test the handlers against a shape the sign-in
// code never actually produces.
func (h *authoringHarness) signIn(email string) *http.Client {
	h.t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar: jar,
		// Stop at the redirect so the cookie is captured without following it.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if resp, _ := h.do(client, "POST", "/api/auth/request", map[string]any{"email": email}); resp.StatusCode != http.StatusOK {
		h.t.Fatalf("requesting a link returned %d", resp.StatusCode)
	}
	token := h.mailer.tokenFor(strings.ToLower(email))
	if token == "" {
		h.t.Fatalf("no sign-in link was sent to %s", email)
	}
	resp, _ := h.do(client, "GET", "/api/auth/callback?token="+url.QueryEscape(token), nil)
	if resp.StatusCode >= 400 {
		h.t.Fatalf("redeeming the link returned %d", resp.StatusCode)
	}
	return client
}

func (h *authoringHarness) do(client *http.Client, method, path string, body any) (*http.Response, map[string]any) {
	h.t.Helper()
	var payload io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, h.server.URL+path, payload)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = h.server.Client()
	}
	resp, err := client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	raw, _ := io.ReadAll(resp.Body)
	json.Unmarshal(raw, &out)
	return resp, out
}

func TestSavingAnAgentRequiresAnAccount(t *testing.T) {
	h := newAuthoringHarness(t)
	resp, body := h.do(nil, "POST", "/api/author/agents",
		map[string]any{"name": "sneaky", "code": "def build(): pass"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous save returned %d, want 401", resp.StatusCode)
	}
	if !strings.Contains(strings.ToLower(body["error"].(string)), "sign in") {
		t.Fatalf("unhelpful refusal: %v", body["error"])
	}
}

func TestVersionHistoryRequiresAnAccount(t *testing.T) {
	h := newAuthoringHarness(t)
	for _, path := range []string{
		"/api/author/agents/1/versions",
		"/api/author/agents/1/versions/1",
	} {
		resp, _ := h.do(nil, "GET", path, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s returned %d, want 401", path, resp.StatusCode)
		}
	}
}

func TestGeneratingDoesNotRequireAnAccount(t *testing.T) {
	// Trying the editor is the demo. Nothing is stored, so nothing needs a name
	// to store it under — the call fails at the agent service, not at the door.
	h := newAuthoringHarness(t)
	resp, _ := h.do(nil, "POST", "/api/author/validate", map[string]any{"code": "x = 1"})
	if resp.StatusCode == http.StatusUnauthorized {
		t.Fatal("validation should not require signing in")
	}
}

func TestTheAgentServiceBeingDownIsABadGatewayNotAPanic(t *testing.T) {
	h := newAuthoringHarness(t)
	resp, body := h.do(nil, "POST", "/api/author/validate", map[string]any{"code": "x = 1"})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("got %d, want 502", resp.StatusCode)
	}
	if body["error"] == nil {
		t.Fatal("no explanation given")
	}
}

// --- with an account -------------------------------------------------------

func (h *authoringHarness) createAgent(client *http.Client, name, code string) int64 {
	h.t.Helper()
	resp, body := h.do(client, "POST", "/api/author/agents", map[string]any{
		"name": name, "code": code, "description": "a test agent",
		"summary": "Tests things.", "graph": map[string]any{"nodes": []string{"a"}},
	})
	if resp.StatusCode != http.StatusCreated {
		h.t.Fatalf("creating %q returned %d: %v", name, resp.StatusCode, body["error"])
	}
	agent, _ := body["agent"].(map[string]any)
	return int64(agent["id"].(float64))
}

func TestASavedAgentBelongsToTheAccountThatMadeIt(t *testing.T) {
	h := newAuthoringHarness(t)
	client := h.signIn("author@example.com")
	id := h.createAgent(client, "mine", "def build(): pass")

	resp, body := h.do(client, "GET", "/api/me/agents", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listing my agents returned %d", resp.StatusCode)
	}
	_ = body

	agent, err := h.store.GetAgent(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if agent.Kind != "authored" {
		t.Fatalf("kind = %q, want authored", agent.Kind)
	}
	if agent.OwnerUserID == 0 {
		t.Fatal("the agent has no owner")
	}
}

func TestOneUserCannotReadOrWriteAnothersAgent(t *testing.T) {
	// The whole point of accounts. A stranger walking the id space must not
	// learn that an agent exists, let alone read its code.
	h := newAuthoringHarness(t)
	owner := h.signIn("owner@example.com")
	stranger := h.signIn("stranger@example.com")

	id := h.createAgent(owner, "private", "def build(): pass  # secret")
	base := "/api/author/agents/" + itoa(id)

	cases := []struct {
		method, path string
		body         any
	}{
		{"GET", base + "/versions", nil},
		{"GET", base + "/versions/1", nil},
		{"POST", base + "/versions", map[string]any{"code": "def build(): pass"}},
		{"POST", base + "/versions/1/restore", nil},
	}
	for _, c := range cases {
		resp, body := h.do(stranger, c.method, c.path, c.body)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s returned %d, want 404", c.method, c.path, resp.StatusCode)
		}
		// 404 rather than 403: telling a stranger the agent exists but is not
		// theirs is still telling them it exists.
		if msg, _ := body["error"].(string); !strings.Contains(msg, "no such agent") {
			t.Errorf("%s %s leaked something: %q", c.method, c.path, msg)
		}
	}

	// The owner is unaffected.
	if resp, _ := h.do(owner, "GET", base+"/versions", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("the owner was locked out: %d", resp.StatusCode)
	}
}

func TestSavingAndRollingBackThroughTheAPI(t *testing.T) {
	h := newAuthoringHarness(t)
	client := h.signIn("editor@example.com")
	id := h.createAgent(client, "iterating", "# version one")
	base := "/api/author/agents/" + itoa(id)

	resp, _ := h.do(client, "POST", base+"/versions", map[string]any{"code": "# version two, broken"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("second save returned %d", resp.StatusCode)
	}

	resp, restored := h.do(client, "POST", base+"/versions/1/restore", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("restore returned %d", resp.StatusCode)
	}
	if restored["code"] != "# version one" {
		t.Fatalf("restored code = %v", restored["code"])
	}
	if int(restored["version"].(float64)) != 3 {
		t.Fatalf("restore should append, not rewind: got version %v", restored["version"])
	}

	// Every revision is still listed.
	_, list := h.do(client, "GET", base+"/versions", nil)
	_ = list
	versions, err := h.store.ListAgentVersions(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 3 {
		t.Fatalf("history has %d entries, want 3", len(versions))
	}
}

func TestAnAgentNeedsANameAndSomeCode(t *testing.T) {
	h := newAuthoringHarness(t)
	client := h.signIn("picky@example.com")

	for _, body := range []map[string]any{
		{"name": "", "code": "def build(): pass"},
		{"name": "nameless", "code": "   "},
	} {
		resp, _ := h.do(client, "POST", "/api/author/agents", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%v returned %d, want 400", body, resp.StatusCode)
		}
	}
}

func TestDuplicateNamesAreTheUsersProblemNotAServerFault(t *testing.T) {
	h := newAuthoringHarness(t)
	client := h.signIn("dup@example.com")
	h.createAgent(client, "taken", "def build(): pass")

	resp, body := h.do(client, "POST", "/api/author/agents",
		map[string]any{"name": "taken", "code": "def build(): pass"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate name returned %d, want 409", resp.StatusCode)
	}
	if msg, _ := body["error"].(string); !strings.Contains(msg, "already has that name") {
		t.Fatalf("unhelpful message: %q", msg)
	}
}

func TestAnEnormousFileIsRefused(t *testing.T) {
	h := newAuthoringHarness(t)
	client := h.signIn("big@example.com")
	resp, _ := h.do(client, "POST", "/api/author/agents", map[string]any{
		"name": "huge", "code": strings.Repeat("# padding\n", 40000),
	})
	if resp.StatusCode < 400 {
		t.Fatalf("a %d KB file was accepted (%d)", 40000*10/1024, resp.StatusCode)
	}
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
