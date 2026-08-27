package llmbroker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const master = "a-master-secret-long-enough"

func box(t *testing.T) *SecretBox {
	t.Helper()
	b, err := NewSecretBox(master)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// --- encryption ------------------------------------------------------------

func TestAKeyRoundTrips(t *testing.T) {
	b := box(t)
	sealed, err := b.Seal("sk-ant-secret-value")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "secret") {
		t.Fatal("the ciphertext contains the plaintext")
	}
	got, err := b.Open(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if got != "sk-ant-secret-value" {
		t.Fatalf("got %q", got)
	}
}

func TestTheSameKeyEncryptsDifferentlyEveryTime(t *testing.T) {
	// A deterministic ciphertext would let anyone with database access tell
	// which users share a key, and confirm a guess by encrypting it.
	b := box(t)
	first, _ := b.Seal("sk-same")
	second, _ := b.Seal("sk-same")
	if first == second {
		t.Fatal("encryption is deterministic")
	}
}

func TestATamperedCiphertextIsRefusedNotDecrypted(t *testing.T) {
	b := box(t)
	sealed, _ := b.Seal("sk-original")
	tampered := []byte(sealed)
	tampered[len(tampered)-1] ^= 'A' // flip something in the tag
	if _, err := b.Open(string(tampered)); err == nil {
		t.Fatal("a tampered ciphertext opened")
	}
}

func TestADifferentMasterCannotOpenIt(t *testing.T) {
	sealed, _ := box(t).Seal("sk-original")
	other, _ := NewSecretBox("a-completely-different-secret")
	if _, err := other.Open(sealed); err != ErrCiphertext {
		t.Fatalf("err = %v, want ErrCiphertext", err)
	}
}

func TestAWeakMasterIsRefusedAtStartup(t *testing.T) {
	if _, err := NewSecretBox("short"); err == nil {
		t.Fatal("a five-character master was accepted")
	}
}

func TestGarbageCiphertextIsAnOrdinaryError(t *testing.T) {
	b := box(t)
	for _, bad := range []string{"", "not-base64!!", "YWJj"} {
		if _, err := b.Open(bad); err != ErrCiphertext {
			t.Errorf("Open(%q) = %v", bad, err)
		}
	}
}

func TestRedactShowsOnlyTheTail(t *testing.T) {
	if got := Redact("sk-ant-api03-abcdef1234"); got != "…1234" {
		t.Fatalf("got %q", got)
	}
	if !strings.HasPrefix(Redact("ab"), "…") {
		t.Fatal("a short key leaked")
	}
}

func TestFingerprintsAreStableAndDistinctAndNotReversible(t *testing.T) {
	a := Fingerprint("sk-one")
	if a != Fingerprint("sk-one") {
		t.Fatal("not stable")
	}
	if a == Fingerprint("sk-two") {
		t.Fatal("collided")
	}
	if strings.Contains(a, "sk-") {
		t.Fatal("the fingerprint contains the key")
	}
}

// --- the brokered path -----------------------------------------------------

type stubStore struct {
	provider, ciphertext, baseURL, model string
	err                                  error
}

func (s stubStore) ModelKeyForAgent(context.Context, int64) (string, string, string, string, error) {
	return s.provider, s.ciphertext, s.baseURL, s.model, s.err
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestTheBrokerSpendsTheUsersKeyAndReturnsOnlyText(t *testing.T) {
	var sawAuth string
	var body map[string]any
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("authorization")
		json.NewDecoder(r.Body).Decode(&body)
		io.WriteString(w, `{"choices":[{"message":{"content":"buy the dip"}}],
			"usage":{"total_tokens":9},"organization":"acme-inc"}`)
	}))
	defer provider.Close()

	b := box(t)
	sealed, _ := b.Seal("sk-user-key")
	broker := New(stubStore{
		provider: string(Compatible), ciphertext: sealed,
		baseURL: provider.URL, model: "some-model",
	}, b, quiet())

	text, err := broker.Ask(context.Background(), 7, "what now?", 100)
	if err != nil {
		t.Fatal(err)
	}
	if text != "buy the dip" {
		t.Fatalf("text = %q", text)
	}
	// Only the text. The agent learns nothing about the account paying.
	if strings.Contains(text, "acme-inc") || strings.Contains(text, "total_tokens") {
		t.Fatal("provider metadata reached the agent")
	}
	if sawAuth != "Bearer sk-user-key" {
		t.Fatalf("the key was not sent: %q", sawAuth)
	}
}

func TestAnAgentWithNoRegisteredKeyIsToldSo(t *testing.T) {
	broker := New(stubStore{provider: string(OpenAI)}, box(t), quiet())
	if _, err := broker.Ask(context.Background(), 1, "hi", 10); err != ErrNoKey {
		t.Fatalf("err = %v, want ErrNoKey", err)
	}
}

func TestAnAgentInALoopIsRateLimited(t *testing.T) {
	// The user's money. A bug in a prompt loop should cost cents.
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer provider.Close()

	b := box(t)
	sealed, _ := b.Seal("sk-user-key")
	broker := New(stubStore{
		provider: string(Compatible), ciphertext: sealed, baseURL: provider.URL,
	}, b, quiet())
	broker.PerAgentPerMinute = 3

	for i := 0; i < 3; i++ {
		if _, err := broker.Ask(context.Background(), 42, "hi", 10); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if _, err := broker.Ask(context.Background(), 42, "hi", 10); err != ErrRateLimited {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	// One noisy agent must not silence another.
	if _, err := broker.Ask(context.Background(), 43, "hi", 10); err != nil {
		t.Fatalf("a different agent was limited: %v", err)
	}
}

func TestTheOutputCapIsEnforcedEvenIfTheAgentAsksForMore(t *testing.T) {
	var asked map[string]any
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&asked)
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer provider.Close()

	b := box(t)
	sealed, _ := b.Seal("sk-user-key")
	broker := New(stubStore{
		provider: string(Compatible), ciphertext: sealed, baseURL: provider.URL,
	}, b, quiet())

	broker.Ask(context.Background(), 1, "hi", 1_000_000)
	if got := asked["max_completion_tokens"].(float64); got != MaxOutputTokens {
		t.Fatalf("max tokens = %v, want %d", got, MaxOutputTokens)
	}
}

func TestAProviderErrorIsPassedOnWithoutTheKey(t *testing.T) {
	// The provider's message is useful ("your credit balance is too low"); the
	// key must not travel with it, even if the provider echoes the request.
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		io.WriteString(w, `{"error":"your credit balance is too low"}`)
	}))
	defer provider.Close()

	b := box(t)
	sealed, _ := b.Seal("sk-user-key")
	broker := New(stubStore{
		provider: string(Compatible), ciphertext: sealed, baseURL: provider.URL,
	}, b, quiet())

	_, err := broker.Ask(context.Background(), 1, "hi", 10)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "credit balance") {
		t.Fatalf("the useful part was lost: %v", err)
	}
	if strings.Contains(err.Error(), "sk-user-key") {
		t.Fatalf("the key leaked into an error: %v", err)
	}
}

func TestRedactKeyScrubsAKeyAProviderEchoedBack(t *testing.T) {
	got := redactKey("HTTP 400: bad key sk-user-key in request", "sk-user-key")
	if strings.Contains(got, "sk-user-key") {
		t.Fatalf("got %q", got)
	}
}

func TestACompatibleProviderNeedsABaseURL(t *testing.T) {
	b := box(t)
	sealed, _ := b.Seal("sk-user-key")
	broker := New(stubStore{provider: string(Compatible), ciphertext: sealed}, b, quiet())
	if _, err := broker.Ask(context.Background(), 1, "hi", 10); err == nil {
		t.Fatal("expected an error about the missing base URL")
	}
}

func TestAnUnknownProviderIsRejected(t *testing.T) {
	b := box(t)
	sealed, _ := b.Seal("sk-user-key")
	broker := New(stubStore{provider: "pigeon-post", ciphertext: sealed}, b, quiet())
	if _, err := broker.Ask(context.Background(), 1, "hi", 10); err == nil {
		t.Fatal("expected an error")
	}
	if ValidProvider("pigeon-post") {
		t.Fatal("ValidProvider accepted nonsense")
	}
}

func TestAnthropicAndGoogleSendTheKeyInAHeaderNotAURL(t *testing.T) {
	// A key in a query string ends up in access logs, proxy logs and error
	// messages, which is to say it has leaked. Asserted against the real
	// request-building code, with the vendor endpoint pointed at a stub.
	cases := []struct {
		name     string
		provider Provider
		header   string
		body     string
		point    func(url string) func()
	}{
		{
			name: "anthropic", provider: Anthropic, header: "x-api-key",
			body: `{"content":[{"type":"text","text":"hello"}]}`,
			point: func(url string) func() {
				old := anthropicBaseURL
				anthropicBaseURL = url
				return func() { anthropicBaseURL = old }
			},
		},
		{
			name: "google", provider: Google, header: "x-goog-api-key",
			body: `{"candidates":[{"content":{"parts":[{"text":"hello"}]}}]}`,
			point: func(url string) func() {
				old := googleBaseURL
				googleBaseURL = url
				return func() { googleBaseURL = old }
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sawHeader, sawQuery, sawAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sawHeader = r.Header.Get(tc.header)
				sawQuery = r.URL.RawQuery
				sawAuth = r.Header.Get("authorization")
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			defer tc.point(srv.URL)()

			b := box(t)
			sealed, _ := b.Seal("sk-secret-value")
			broker := New(stubStore{
				provider: string(tc.provider), ciphertext: sealed, model: "a-model",
			}, b, quiet())

			text, err := broker.Ask(context.Background(), 1, "hi", 50)
			if err != nil {
				t.Fatal(err)
			}
			if text != "hello" {
				t.Fatalf("text = %q", text)
			}
			if sawHeader != "sk-secret-value" {
				t.Fatalf("%s = %q; the key did not travel in its header", tc.header, sawHeader)
			}
			if strings.Contains(sawQuery, "sk-secret-value") {
				t.Fatalf("the key appeared in the query string: %q", sawQuery)
			}
			if strings.Contains(sawAuth, "sk-secret-value") {
				t.Fatal("the key was also sent in an Authorization header")
			}
		})
	}
}
