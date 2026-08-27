package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestGenerateSignatureFixture(t *testing.T) {
	if os.Getenv("ARENA_WRITE_FIXTURE") != "1" {
		t.Skip("set ARENA_WRITE_FIXTURE=1 to regenerate")
	}
	apiKey := "ata_EXAMPLEKEYFORTHEFIXTUREONLY0000000000000"
	sum := sha256.Sum256([]byte(apiKey))
	secret := hex.EncodeToString(sum[:])
	timestamp := "1735689600"
	body := `{"agent_id":7,"session_id":"fixture","tick":3}`
	signature := Sign(secret, timestamp, []byte(body))

	out := map[string]any{
		"_comment": "Pins the webhook signature scheme across every language that has to reproduce it. " +
			"The signing secret is the SHA-256 hex digest of the API key, not the key itself: the arena " +
			"stores only the digest, so that is what both sides can sign with. The signed message is the " +
			"timestamp, a literal '.', then the request body exactly as it goes on the wire.",
		"api_key":        apiKey,
		"signing_secret": secret,
		"timestamp":      timestamp,
		"body":           body,
		"signature":      signature,
		"headers": map[string]string{
			"X-Arena-Timestamp": timestamp,
			"X-Arena-Signature": signature,
		},
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	if err := os.WriteFile("../../../schemas/fixtures/webhook_signature.json", append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
