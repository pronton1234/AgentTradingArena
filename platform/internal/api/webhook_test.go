package api

import "testing"

func TestWebhookURLValidation(t *testing.T) {
	// A submitted URL is fetched by the server, which makes registration a
	// server-side request forgery primitive unless it is constrained.
	refused := map[string]string{
		"empty":            "",
		"plain http":       "http://example.com/decide",
		"loopback name":    "https://localhost/decide",
		"loopback ip":      "https://127.0.0.1/decide",
		"ipv6 loopback":    "https://[::1]/decide",
		"private range":    "https://10.0.0.5/decide",
		"private 192":      "https://192.168.1.20/decide",
		"link local":       "https://169.254.10.1/decide",
		"cloud metadata":   "https://169.254.169.254/latest/meta-data/",
		"internal suffix":  "https://vault.internal/decide",
		"mdns suffix":      "https://printer.local/decide",
		"embedded creds":   "https://user:pass@example.com/decide",
		"no host":          "https:///decide",
		"not a url":        "://::::",
	}
	for name, raw := range refused {
		t.Run(name, func(t *testing.T) {
			if err := validateWebhookURL(raw); err == nil {
				t.Errorf("%q should have been refused", raw)
			}
		})
	}

	allowed := []string{
		"https://example.com/decide",
		"https://agents.someone.dev:8443/hook",
		"https://8.8.8.8/decide",
	}
	for _, raw := range allowed {
		if err := validateWebhookURL(raw); err != nil {
			t.Errorf("%q should have been allowed: %v", raw, err)
		}
	}
}

func TestPrivateHostDetection(t *testing.T) {
	for _, host := range []string{"localhost", "app.localhost", "db.internal", "nas.local",
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.0.1", "169.254.169.254", "0.0.0.0"} {
		if !isPrivateHost(host) {
			t.Errorf("%q should be treated as private", host)
		}
	}
	for _, host := range []string{"example.com", "8.8.8.8", "1.1.1.1", "agents.dev"} {
		if isPrivateHost(host) {
			t.Errorf("%q should be treated as public", host)
		}
	}
}
