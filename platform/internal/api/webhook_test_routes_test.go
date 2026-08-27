package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

func webhookTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "wh.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	api := &Server{
		Store:    st,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		RepoRoot: filepath.Join("..", "..", ".."),
		Version:  "test",
	}
	srv := httptest.NewServer(api.Routes())
	t.Cleanup(srv.Close)
	return srv
}

func postTest(t *testing.T, srv *httptest.Server, body map[string]any) webhookTestResult {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := srv.Client().Post(srv.URL+"/api/webhooks/test", "application/json", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out webhookTestResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTestingAWebhookIsAlwaysA200WithTheDiagnosis(t *testing.T) {
	// It is a debugging tool. Returning a 4xx would put the interesting part
	// in a status code and leave the author with nothing to read.
	srv := webhookTestServer(t)
	out := postTest(t, srv, map[string]any{"url": "http://example.com/decide", "api_key": "ata_x"})

	if out.OK {
		t.Fatal("a plain-http URL was accepted")
	}
	if out.Problem == "" || out.Hint == "" {
		t.Fatalf("no diagnosis given: %+v", out)
	}
}

func TestAPrivateAddressIsRefusedWithAnExplanation(t *testing.T) {
	// The single most common thing someone tries first, and the error has to
	// tell them what to do instead.
	srv := webhookTestServer(t)
	for _, url := range []string{
		"https://localhost/decide",
		"https://127.0.0.1/decide",
		"https://10.0.0.5/decide",
		"https://169.254.169.254/latest/meta-data/",
	} {
		out := postTest(t, srv, map[string]any{"url": url, "api_key": "ata_x"})
		if out.OK {
			t.Errorf("%s was accepted", url)
		}
		if !strings.Contains(out.Hint, "tunnel") {
			t.Errorf("%s: the hint does not mention a tunnel: %q", url, out.Hint)
		}
	}
}

func TestTestingWithoutAKeyIsRefusedBecauseItWouldProveNothing(t *testing.T) {
	srv := webhookTestServer(t)
	out := postTest(t, srv, map[string]any{"url": "https://example.com/decide"})
	if out.OK {
		t.Fatal("a test with no key succeeded")
	}
	if !strings.Contains(out.Problem, "API key") {
		t.Fatalf("problem = %q", out.Problem)
	}
}

func TestEveryFailureCarriesAHintThatNamesTheFix(t *testing.T) {
	// The arena's own errors are accurate and unhelpful to somebody seeing
	// them for the first time.
	cases := map[string]string{
		"webhook returned HTTP 401":                         "sha256",
		"webhook returned HTTP 404":                         "URL",
		"webhook returned HTTP 405":                         "POST",
		"webhook returned HTTP 500":                         "200",
		"webhook call failed: context deadline exceeded":    "five seconds",
		"undecodable webhook response: bad json":            "decision_response",
		"webhook call failed: dial tcp: connection refused": "tunnel",
	}
	for problem, want := range cases {
		if hint := hintFor(problem); !strings.Contains(hint, want) {
			t.Errorf("hintFor(%q) = %q, expected it to mention %q", problem, hint, want)
		}
	}
	// And an unrecognised failure still says something rather than nothing.
	if hintFor("something nobody anticipated") == "" {
		t.Error("an unknown failure produced no hint at all")
	}
}

func TestTheContractFixturesAreServedFromTheSharedFiles(t *testing.T) {
	// The docs page reads these. Serving a copy would let the documentation
	// drift from the thing every language validates against.
	srv := webhookTestServer(t)

	for path, mustHave := range map[string]string{
		"/api/contract/decision-request": "risk_limits",
		"/api/contract/signature":        "signing_secret",
	} {
		resp, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s returned %d", path, resp.StatusCode)
		}
		if !strings.Contains(string(raw), mustHave) {
			t.Errorf("%s does not look like the real fixture", path)
		}
		var parsed map[string]any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Errorf("%s is not valid JSON: %v", path, err)
		}
	}
}

func TestTheSignatureFixtureServedIsTheOneTheStartersAreCheckedAgainst(t *testing.T) {
	srv := webhookTestServer(t)
	resp, err := srv.Client().Get(srv.URL + "/api/contract/signature")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var f struct {
		APIKey        string `json:"api_key"`
		SigningSecret string `json:"signing_secret"`
	}
	json.NewDecoder(resp.Body).Decode(&f)

	if HashAPIKey(f.APIKey) != f.SigningSecret {
		t.Fatal("the served fixture's secret is not the digest of its key")
	}
}
