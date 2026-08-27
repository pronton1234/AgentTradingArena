package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// signatureFixture is the shared description of the webhook signature scheme.
//
// Every language that has to reproduce the scheme validates against this file,
// the same way the wire contract is pinned. A scheme described only in prose
// drifts from the code that implements it, and the failure mode is somebody's
// self-hosted agent being silently refused.
type signatureFixture struct {
	APIKey        string            `json:"api_key"`
	SigningSecret string            `json:"signing_secret"`
	Timestamp     string            `json:"timestamp"`
	Body          string            `json:"body"`
	Signature     string            `json:"signature"`
	Headers       map[string]string `json:"headers"`
}

func fixturePath(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "schemas", "fixtures", "webhook_signature.json")
}

func TestTheSignatureFixtureMatchesTheRealSigner(t *testing.T) {
	raw, err := os.ReadFile(fixturePath(t))
	if err != nil {
		t.Skipf("fixture not generated yet: %v", err)
	}
	var f signatureFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}

	// The signing secret really is the digest of the API key.
	sum := sha256.Sum256([]byte(f.APIKey))
	if got := hex.EncodeToString(sum[:]); got != f.SigningSecret {
		t.Fatalf("signing secret = %s, want sha256(api_key) = %s", f.SigningSecret, got)
	}

	if got := Sign(f.SigningSecret, f.Timestamp, []byte(f.Body)); got != f.Signature {
		t.Fatalf("Sign produced %s, fixture says %s", got, f.Signature)
	}
	if f.Headers["X-Arena-Signature"] != f.Signature {
		t.Fatal("the fixture's headers disagree with its own signature")
	}
}

func TestSigningIsSensitiveToEveryPart(t *testing.T) {
	// If any of these did not change the signature, the scheme would not be
	// doing what the docs claim it does.
	base := Sign("secret", "1735689600", []byte(`{"a":1}`))
	for name, got := range map[string]string{
		"a different secret":    Sign("other", "1735689600", []byte(`{"a":1}`)),
		"a different timestamp": Sign("secret", "1735689601", []byte(`{"a":1}`)),
		"a different body":      Sign("secret", "1735689600", []byte(`{"a":2}`)),
		"reordered json":        Sign("secret", "1735689600", []byte(`{"a":1,"b":2}`)),
	} {
		if got == base {
			t.Errorf("%s produced the same signature", name)
		}
	}
}

func TestTheTimestampCannotBeSlidIntoTheBody(t *testing.T) {
	// The separator exists so that signing "1.23" + body cannot be confused
	// with signing "1" + ".23" + body. Without it the two are the same bytes.
	a := Sign("secret", "12", []byte(`3{"a":1}`))
	b := Sign("secret", "123", []byte(`{"a":1}`))
	if a == b {
		t.Fatal("the timestamp and body are ambiguous without a separator")
	}
}
