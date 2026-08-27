package agents

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The starter servers must accept what this package actually sends.
//
// The fixture already pins Sign, and each starter is tested against the
// fixture in its own language. This closes the loop directly: the real signer
// here, the real starter over there, a real socket in between. It is the one
// arrangement that cannot pass while somebody's self-hosted agent is being
// refused in production.
//
// Loopback on purpose. The SSRF guard on the production client refuses private
// addresses, which is correct and is why it is not used here — what is under
// test is the signature, not the dialer.
func TestTheStartersAcceptWhatWeActuallySign(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	python := filepath.Join(root, "agents", ".venv", "bin", "python")
	if _, err := os.Stat(python); err != nil {
		t.Skip("the agents virtualenv is not built")
	}

	// The signing secret is the digest of the API key — the arena stores only
	// the digest, so that is what both sides can sign with.
	const apiKey = "ata_compatibility_check_key"
	sum := sha256.Sum256([]byte(apiKey))
	secret := hex.EncodeToString(sum[:])

	starters := map[string][]string{
		"python": {python, filepath.Join(root, "starters", "python", "server.py")},
		"typescript": {
			"node", "--experimental-strip-types",
			filepath.Join(root, "starters", "typescript", "server.ts"),
		},
	}

	for name, argv := range starters {
		t.Run(name, func(t *testing.T) {
			if _, err := exec.LookPath(argv[0]); err != nil {
				t.Skipf("%s is not installed", argv[0])
			}
			port := freePort(t)
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Env = append(os.Environ(),
				"ARENA_API_KEY="+apiKey,
				"PORT="+strconv.Itoa(port),
				"HOST=127.0.0.1",
			)
			if err := cmd.Start(); err != nil {
				t.Fatalf("starting %s: %v", name, err)
			}
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			})

			url := "http://127.0.0.1:" + strconv.Itoa(port) + "/"
			waitFor(t, url)

			bundle, err := os.ReadFile(
				filepath.Join(root, "schemas", "fixtures", "decision_request.json"))
			if err != nil {
				t.Fatal(err)
			}

			// Signed exactly as Webhook.Decide signs it.
			timestamp := strconv.FormatInt(time.Now().Unix(), 10)
			signature := Sign(secret, timestamp, bundle)

			decision := post(t, url, bundle, map[string]string{
				"X-Arena-Timestamp": timestamp,
				"X-Arena-Signature": signature,
			})
			if decision.status != http.StatusOK {
				t.Fatalf("a correctly signed request was refused with %d: %s",
					decision.status, decision.body)
			}

			// And what came back has to be a decision this package can read.
			var parsed Decision
			if err := json.Unmarshal([]byte(decision.body), &parsed); err != nil {
				t.Fatalf("the starter's answer is not a decision: %v", err)
			}
			if len(parsed.Actions) == 0 {
				t.Fatal("the starter returned no actions at all")
			}

			// A forged signature must be refused, or the starter is teaching
			// its author to run an open endpoint.
			forged := post(t, url, bundle, map[string]string{
				"X-Arena-Timestamp": timestamp,
				"X-Arena-Signature": Sign("not-the-secret", timestamp, bundle),
			})
			if forged.status == http.StatusOK {
				t.Fatal("the starter accepted a forged signature")
			}

			// So must a replay, however genuine its signature.
			old := strconv.FormatInt(time.Now().Unix()-9999, 10)
			replayed := post(t, url, bundle, map[string]string{
				"X-Arena-Timestamp": old,
				"X-Arena-Signature": Sign(secret, old, bundle),
			})
			if replayed.status == http.StatusOK {
				t.Fatal("the starter accepted a replayed request")
			}
		})
	}
}

type response struct {
	status int
	body   string
}

func post(t *testing.T, url string, body []byte, headers map[string]string) response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return response{status: resp.StatusCode, body: string(raw)}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func waitFor(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := (&http.Client{Timeout: time.Second}).Get(url)
		if err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("%s never came up", url)
}
