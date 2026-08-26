package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// LogMailer prints the link instead of sending it.
//
// The default in development. Running the whole platform locally should not
// require an email provider, and printing the link is faster than checking an
// inbox anyway. It says loudly what it is doing so this is never mistaken for
// working email in production.
type LogMailer struct{ Log *slog.Logger }

func (m LogMailer) Send(_ context.Context, to, subject, body string) error {
	m.Log.Warn("email not configured — printing the sign-in link instead",
		"to", to, "subject", subject)
	fmt.Printf("\n─── sign-in link for %s ───\n%s\n───\n\n", to, body)
	return nil
}

// ResendMailer sends through Resend, whose free tier is ample here.
type ResendMailer struct {
	APIKey string
	From   string
	Client *http.Client
}

func NewResendMailer(apiKey, from string) *ResendMailer {
	return &ResendMailer{
		APIKey: apiKey,
		From:   from,
		Client: &http.Client{Timeout: 15 * time.Second},
	}
}

func (m *ResendMailer) Send(ctx context.Context, to, subject, body string) error {
	payload, err := json.Marshal(map[string]any{
		"from": m.From, "to": []string{to}, "subject": subject, "text": body,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.resend.com/emails", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.APIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		// The body carries the actual reason (unverified domain, bad address);
		// a bare status code would send someone hunting for hours.
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("resend returned %d: %s", resp.StatusCode, detail)
	}
	return nil
}

// slogLogger and defaultQuietLogger keep the test helpers honest without
// dragging a logging dependency into every call site.
type slogLogger = slog.Logger

func defaultQuietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}
