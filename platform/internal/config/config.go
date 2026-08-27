// Package config reads the platform's settings from the environment.
//
// Environment variables rather than a config file because the deployment target
// is Cloud Run, where that is the native mechanism. Every setting has a working
// default so `go run ./cmd/server` starts with no configuration at all.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	// HTTP
	Addr string
	// Comma-separated allowed origins for the browser; "*" in development.
	CORSOrigins []string

	// Storage. A DSN scheme other than sqlite selects a different Store
	// implementation; today only SQLite exists.
	DatabaseURL string

	// Where the arena-engine binary lives.
	EnginePath string
	// Where downloaded market data CSVs are cached.
	DataDir string
	// The built dashboard. Serving it from the platform gives the browser one
	// origin for the page, the API and the socket.
	FrontendDir string

	// The repository root, for serving the shared contract fixtures.
	RepoRoot string

	// Where the engine subprocess can reach this platform, for the webhook
	// signing proxy. Loopback by default, since the engine runs here.
	SelfURL string

	// The Python agent service.
	AgentServiceURL string
	AgentTimeout    time.Duration

	// The sandbox that runs user-submitted code. Empty disables authored
	// agents entirely, which is the right default: a platform that has not
	// been given somewhere safe to run strangers' code should not run it.
	SandboxURL     string
	SandboxTimeout time.Duration
	// Shared secret the sandbox presents when calling back for a model
	// completion. Empty closes that route.
	SandboxToken string

	// Master secret for encrypting users' provider keys. In production this
	// comes from Secret Manager. Empty means the platform will not accept a
	// key at all, rather than storing one in the clear.
	ModelKeySecret string

	// Live arena
	TickInterval    time.Duration
	StartingCash    float64
	ArenaSymbols    []string
	AutoStartArena  bool
	MaxBacktestJobs int

	// Market data
	CoinbaseWSURL string
	// Kalshi. The private key is read from a file path, never from an
	// environment variable directly: keys in the environment leak into process
	// listings, crash dumps and logs.
	KalshiAPIKeyID     string
	KalshiPrivateKey   string
	KalshiBaseURL      string
	EquityQuoteBaseURL string

	// LLM budget for live ticks. 1 means every tick.
	LLMEveryNTicks int

	// Accounts. Without a Resend key the platform prints sign-in links to the
	// log instead of emailing them, which is the right default for local work.
	PublicBaseURL string
	ResendAPIKey  string
	MailFrom      string

	// Signing in with Google. Both blank is the normal local state: the front
	// end then offers only the emailed link.
	GoogleClientID     string
	GoogleClientSecret string

	// Payments. Without a secret key there is nothing to sell, so every gate
	// is open — a coherent way to run this, and the default everywhere but
	// production.
	StripeSecretKey      string
	StripeWebhookSecret  string
	StripePricePro       string
	StripePriceUnlimited string
}

func Load() (Config, error) {
	home, _ := os.UserHomeDir()
	root := repoRoot()

	c := Config{
		Addr:        env("ARENA_ADDR", ":8080"),
		CORSOrigins: splitList(env("ARENA_CORS_ORIGINS", "http://localhost:5173,http://127.0.0.1:5173")),
		DatabaseURL: env("ARENA_DATABASE_URL", "sqlite://"+filepath.Join(root, "data", "arena.db")),
		EnginePath:  env("ARENA_ENGINE_PATH", filepath.Join(root, "engine", "target", "release", "arena-engine")),
		DataDir:     env("ARENA_DATA_DIR", filepath.Join(root, "data")),
		FrontendDir: env("ARENA_FRONTEND_DIR", filepath.Join(root, "frontend", "dist")),
		// Explicit in a deployment, where the source tree is not laid out the
		// way repoRoot() infers from — it looks for engine/Cargo.toml, and a
		// deployed machine has the built binary without the Rust sources.
		RepoRoot:        env("ARENA_REPO_ROOT", root),
		SelfURL:         env("ARENA_SELF_URL", "http://127.0.0.1"+env("ARENA_ADDR", ":8080")),
		AgentServiceURL: env("ARENA_AGENT_URL", "http://127.0.0.1:8100"),
		AgentTimeout:    envDuration("ARENA_AGENT_TIMEOUT", 20*time.Second),
		SandboxURL:      env("ARENA_SANDBOX_URL", ""),
		SandboxTimeout:  envDuration("ARENA_SANDBOX_TIMEOUT", 30*time.Second),
		SandboxToken:    env("ARENA_SANDBOX_TOKEN", ""),
		ModelKeySecret:  env("ARENA_MODEL_KEY_SECRET", ""),
		TickInterval:    envDuration("ARENA_TICK_INTERVAL", 30*time.Second),
		StartingCash:    envFloat("ARENA_STARTING_CASH", 100_000),
		ArenaSymbols:    splitList(env("ARENA_SYMBOLS", "BTC-USD,ETH-USD")),
		AutoStartArena:  envBool("ARENA_AUTOSTART", false),
		MaxBacktestJobs: envInt("ARENA_MAX_JOBS", 2),
		CoinbaseWSURL:   env("ARENA_COINBASE_WS", "wss://ws-feed.exchange.coinbase.com"),
		KalshiAPIKeyID:  env("KALSHI_API_KEY_ID", ""),
		// Default outside the repository on purpose. A private key inside a git
		// working tree is one `git add -A` away from being published.
		KalshiPrivateKey:     env("KALSHI_PRIVATE_KEY_PATH", filepath.Join(home, ".config", "agent-trading-arena", "kalshi_key.pem")),
		KalshiBaseURL:        env("KALSHI_BASE_URL", "https://api.elections.kalshi.com/trade-api/v2"),
		EquityQuoteBaseURL:   env("ARENA_EQUITY_QUOTE_URL", "https://query1.finance.yahoo.com"),
		LLMEveryNTicks:       envInt("ARENA_LLM_EVERY_N_TICKS", 1),
		PublicBaseURL:        env("ARENA_PUBLIC_URL", "http://localhost:8080"),
		ResendAPIKey:         env("RESEND_API_KEY", ""),
		MailFrom:             env("ARENA_MAIL_FROM", "Agent Trading Arena <onboarding@resend.dev>"),
		GoogleClientID:       env("GOOGLE_CLIENT_ID", ""),
		GoogleClientSecret:   env("GOOGLE_CLIENT_SECRET", ""),
		StripeSecretKey:      env("STRIPE_SECRET_KEY", ""),
		StripeWebhookSecret:  env("STRIPE_WEBHOOK_SECRET", ""),
		StripePricePro:       env("STRIPE_PRICE_PRO", ""),
		StripePriceUnlimited: env("STRIPE_PRICE_UNLIMITED", ""),
	}

	if c.MaxBacktestJobs < 1 {
		return c, fmt.Errorf("ARENA_MAX_JOBS must be at least 1, got %d", c.MaxBacktestJobs)
	}
	if c.TickInterval < time.Second {
		return c, fmt.Errorf("ARENA_TICK_INTERVAL must be at least 1s, got %s", c.TickInterval)
	}
	return c, nil
}

// SQLitePath returns the file path when the DSN is SQLite, or "" otherwise.
func (c Config) SQLitePath() string {
	if strings.HasPrefix(c.DatabaseURL, "sqlite://") {
		return strings.TrimPrefix(c.DatabaseURL, "sqlite://")
	}
	return ""
}

// KalshiConfigured reports whether both halves of the Kalshi credential are
// present. Half a credential is a misconfiguration worth reporting, not a
// reason to silently skip the integration.
func (c Config) KalshiConfigured() bool {
	if c.KalshiAPIKeyID == "" {
		return false
	}
	_, err := os.Stat(c.KalshiPrivateKey)
	return err == nil
}

// repoRoot walks up from the working directory looking for the repository
// layout, so the server runs correctly from anywhere in the tree.
func repoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "engine", "Cargo.toml")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	wd, _ := os.Getwd()
	return wd
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v, err := strconv.Atoi(env(key, "")); err == nil {
		return v
	}
	return fallback
}

func envFloat(key string, fallback float64) float64 {
	if v, err := strconv.ParseFloat(env(key, ""), 64); err == nil {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v, err := strconv.ParseBool(env(key, "")); err == nil {
		return v
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if v, err := time.ParseDuration(env(key, "")); err == nil {
		return v
	}
	return fallback
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
