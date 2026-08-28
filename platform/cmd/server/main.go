// Command server runs the Agent Trading Arena platform: the backtest job queue,
// the REST API, the WebSocket fan-out, and (when enabled) the live arena.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/agents"
	"github.com/pronton1234/agent-trading-arena/platform/internal/api"
	"github.com/pronton1234/agent-trading-arena/platform/internal/arena"
	"github.com/pronton1234/agent-trading-arena/platform/internal/auth"
	"github.com/pronton1234/agent-trading-arena/platform/internal/billing"
	"github.com/pronton1234/agent-trading-arena/platform/internal/calendar"
	"github.com/pronton1234/agent-trading-arena/platform/internal/config"
	"github.com/pronton1234/agent-trading-arena/platform/internal/duel"
	"github.com/pronton1234/agent-trading-arena/platform/internal/engineproc"
	"github.com/pronton1234/agent-trading-arena/platform/internal/jobs"
	"github.com/pronton1234/agent-trading-arena/platform/internal/liverun"
	"github.com/pronton1234/agent-trading-arena/platform/internal/llmbroker"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
	"github.com/pronton1234/agent-trading-arena/platform/internal/ws"
)

const version = "0.1.0"

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: levelFromEnv(),
	}))
	slog.SetDefault(log)

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}

	dbPath := cfg.SQLitePath()
	if dbPath == "" {
		return fmt.Errorf("only sqlite:// database URLs are supported so far, got %q", cfg.DatabaseURL)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return fmt.Errorf("creating the data directory: %w", err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	log.Info("storage ready", "path", dbPath)

	catalog := marketdata.NewCatalog()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Seed the instrument table so the API can serve it before any session runs.
	for _, inst := range catalog.List() {
		if err := st.UpsertInstrument(ctx, inst); err != nil {
			log.Warn("could not persist instrument", "symbol", inst.Symbol, "err", err)
		}
	}

	runner := engineproc.New(cfg.EnginePath)
	if err := runner.Available(); err != nil {
		// Not fatal: the API, the arena and the frontend are all still useful
		// without the backtest engine, and failing to boot over it would be
		// disproportionate. Backtest jobs will report the same error.
		log.Warn("backtest engine unavailable", "err", err)
	} else {
		log.Info("backtest engine ready", "path", cfg.EnginePath)
	}

	history := marketdata.NewHistory(cfg.DataDir, catalog, log)
	queue := jobs.NewQueue(st, runner, history, jobs.Options{
		Workers:      cfg.MaxBacktestJobs,
		AgentURL:     cfg.AgentServiceURL,
		AgentTimeout: cfg.AgentTimeout,
		SandboxURL:   cfg.SandboxURL,
		Logger:       log,
	})
	queue.Start(ctx)
	defer queue.Stop()
	log.Info("backtest queue started", "workers", cfg.MaxBacktestJobs)

	hub := ws.NewHub(log, cfg.CORSOrigins)

	// Sign-in. Without a mail provider the links are printed to the log, which
	// is faster than checking an inbox while developing and says loudly that
	// email is not configured.
	var mailer auth.Mailer = auth.LogMailer{Log: log}
	if cfg.ResendAPIKey != "" {
		mailer = auth.NewResendMailer(cfg.ResendAPIKey, cfg.MailFrom)
		log.Info("email configured", "from", cfg.MailFrom)
	}
	authService := auth.New(st, mailer, cfg.PublicBaseURL, log)

	// The redirect URI is derived rather than configured. It has to match what
	// is registered on the OAuth client byte for byte, and two settings that
	// must agree is one more chance for them not to.
	google := &auth.Google{
		ClientID:     cfg.GoogleClientID,
		ClientSecret: cfg.GoogleClientSecret,
		RedirectURL:  strings.TrimRight(cfg.PublicBaseURL, "/") + "/api/auth/google/callback",
	}
	if google.Configured() {
		log.Info("google sign-in enabled", "redirect_uri", google.RedirectURL)
	}

	billingService := &billing.Service{
		Store: st,
		Stripe: &billing.Stripe{
			SecretKey:     cfg.StripeSecretKey,
			WebhookSecret: cfg.StripeWebhookSecret,
			PriceIDs: map[billing.Tier]string{
				billing.Pro:       cfg.StripePricePro,
				billing.Unlimited: cfg.StripePriceUnlimited,
			},
			BaseURL: strings.TrimRight(cfg.PublicBaseURL, "/"),
		},
		Log: log,
	}
	if billingService.Enabled() {
		log.Info("billing enabled", "webhook_verified", cfg.StripeWebhookSecret != "")
	} else {
		// Worth saying out loud: with no key, the paywall is not merely
		// bypassed, it is deliberately absent, and every gate is open.
		log.Info("billing disabled — every plan limit is open")
	}

	// Serve the built dashboard from this process when one exists, so the whole
	// app is a single origin on one port. Absent in development, where Vite
	// serves it and proxies the API.
	var static http.Handler
	if site := api.NewStaticSite(cfg.FrontendDir); site != nil {
		static = site
		log.Info("serving the dashboard", "dir", cfg.FrontendDir)
	} else {
		log.Info("no built dashboard found; API only",
			"looked_in", cfg.FrontendDir, "hint", "run `make frontend`")
	}

	// Model brokering, if this deployment has been given somewhere to keep the
	// keys. Without a master secret the platform refuses to accept a key at all
	// rather than holding one in the clear, so both of these stay nil and the
	// key routes answer 501.
	var secretBox *llmbroker.SecretBox
	var broker *llmbroker.Broker
	if cfg.ModelKeySecret != "" {
		box, err := llmbroker.NewSecretBox(cfg.ModelKeySecret)
		if err != nil {
			log.Error("model key encryption is misconfigured", "err", err)
			return err
		}
		secretBox = box
		broker = llmbroker.New(st, box, log)
		log.Info("model brokering enabled")
	} else {
		log.Info("model brokering disabled (set ARENA_MODEL_KEY_SECRET to enable)")
	}

	if cfg.SandboxURL != "" && cfg.SandboxToken == "" {
		// The sandbox calls back to spend users' money. Without a shared secret
		// that route is closed, which would leave every ask_model() silently
		// returning nothing — better to say so at start-up.
		log.Warn("a sandbox is configured but ARENA_SANDBOX_TOKEN is not set; " +
			"agents will not be able to call a model")
	}

	// The reference agents exist whether or not a live session is running: the
	// ladder shows them as its rungs and the landing page names them.
	if err := arena.EnsureBenchmarks(ctx, st); err != nil {
		log.Error("could not register the reference agents", "err", err)
		return err
	}

	// The ladder. Duels need the engine to run them; without one they are
	// simply unavailable rather than half-working.
	var duels *duel.Service
	if err := runner.Available(); err == nil {
		duels = duel.New(st, runner, log)
		duels.DataDir = cfg.DataDir
		duels.AgentURL = cfg.AgentServiceURL
		duels.SandboxURL = cfg.SandboxURL
		duels.SelfURL = cfg.SelfURL
		log.Info("duels enabled", "sandbox", cfg.SandboxURL != "")
	} else {
		log.Info("duels disabled (no engine binary)")
	}

	// Market data for the chart and the search box.
	//
	// Kalshi is built here as well as in the arena: search must work whether
	// or not a live session is running, and the two clients are stateless
	// enough that sharing one across a session boundary would be the more
	// surprising choice.
	candles := marketdata.NewCandles(catalog)
	var kalshiFeed *marketdata.Kalshi
	if cfg.KalshiAPIKeyID != "" && cfg.KalshiPrivateKey != "" {
		if key, err := marketdata.LoadPrivateKey(cfg.KalshiPrivateKey); err != nil {
			log.Warn("prediction markets will not appear in search", "err", err)
		} else {
			kalshiFeed = marketdata.NewKalshi(cfg.KalshiBaseURL, cfg.KalshiAPIKeyID, key, log)
		}
	}
	// Charting a prediction market needs the same signed client search does.
	// Left nil, event charts report that plainly rather than failing obscurely.
	candles.Kalshi = kalshiFeed
	if kalshiFeed != nil {
		log.Info("prediction market history enabled")
		// Walking Kalshi's whole open book takes about twelve seconds. Doing it
		// now, in the background, means the first person to use the search box
		// does not.
		kalshiFeed.WarmSearchIndex(ctx)
	}

	// Live runs: somebody's own agent on real prices, with paper money.
	//
	// Needs both an engine to price fills and a sandbox to run the code in.
	// Without either it is simply unavailable, which the API reports plainly
	// rather than failing per request.
	var liveRuns *liverun.Service
	if runner.Available() == nil && cfg.SandboxURL != "" {
		liveRuns = liverun.New(st, liverun.Options{
			EnginePath:      cfg.EnginePath,
			SandboxURL:      cfg.SandboxURL,
			DecisionTimeout: cfg.SandboxTimeout,
			Catalog:         catalog,
			Calendar:        calendar.NewRegistry(),
			Log:             log,
			// Feeds are built per run rather than shared. A feed is a stateful
			// subscription: two arenas reading one would each see roughly half
			// the ticks, and neither would know it.
			NewFeeds: func(symbols []string) ([]marketdata.Feed, []model.Instrument, error) {
				return buildLiveFeeds(symbols, catalog, kalshiFeed, cfg, log)
			},
		})
		// Runs cannot survive a restart — their engine process died with the
		// platform — so the record is corrected rather than left claiming they
		// are still going, which would count against their owners forever.
		if err := liveRuns.Reconcile(ctx); err != nil {
			log.Warn("could not reconcile live runs after restart", "err", err)
		}
		log.Info("live agent runs enabled", "max_concurrent", liverun.MaxConcurrent)
	} else {
		log.Info("live agent runs disabled (needs an engine and a sandbox)")
	}

	srv := &api.Server{
		Store:        st,
		Queue:        queue,
		Catalog:      catalog,
		Candles:      candles,
		Search:       marketdata.NewSearch(candles, kalshiFeed),
		Log:          log,
		AgentURL:     cfg.AgentServiceURL,
		CORSOrigins:  cfg.CORSOrigins,
		WS:           hub,
		Static:       static,
		Auth:         authService,
		Google:       google,
		Billing:      billingService,
		Kalshi:       kalshiFeed,
		LiveRuns:     liveRuns,
		Broker:       broker,
		SecretBox:    secretBox,
		SandboxToken: cfg.SandboxToken,
		DataDir:      cfg.DataDir,
		RepoRoot:     cfg.RepoRoot,
		Duels:        duels,
		// 120 authenticated requests a minute per key: enough for an owner to
		// poll their agent's standing, far short of monopolising the service.
		Limiter: api.NewRateLimiter(120, time.Minute),
		Version: version,
		Started: time.Now(),
	}

	// The live arena is opt-in. It holds a long-lived connection to an
	// exchange and calls an LLM every tick, so starting it by default would be
	// a surprising thing for `go run` to do.
	if cfg.AutoStartArena {
		go startArena(ctx, cfg, st, hub, catalog, srv, log)
	} else {
		log.Info("live arena disabled (set ARENA_AUTOSTART=1 to enable)")
	}

	httpServer := &http.Server{
		Addr:    cfg.Addr,
		Handler: srv.Routes(),
		// Generous read/write timeouts: a backtest result can be several
		// megabytes, and a slow client should not have it truncated.
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errCh:
		return err
	case sig := <-stop:
		log.Info("shutting down", "signal", sig.String())
	}

	// Give in-flight requests a moment to finish before dropping them.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Warn("shutdown was not clean", "err", err)
	}
	cancel()
	queue.Stop()
	return nil
}

// startArena assembles and runs the live session in the background.
//
// A failure here is logged and the process keeps serving: backtests, the API
// and the frontend are all still useful without a live session, and exiting
// over an exchange that is briefly unreachable would be disproportionate.
// agentWaitTimeout bounds how long the arena waits for the agent service.
//
// Generous: on a cold machine the first import of langgraph and pydantic can
// take the better part of a minute, and giving up early costs a live session
// that then needs a human to notice.
const agentWaitTimeout = 3 * time.Minute

func waitForAgents(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	client := agents.NewHosted(cfg.AgentServiceURL, cfg.AgentTimeout, log)
	deadline := time.Now().Add(agentWaitTimeout)
	var lastErr error

	for attempt := 1; time.Now().Before(deadline); attempt++ {
		if err := client.Health(ctx); err == nil {
			if attempt > 1 {
				log.Info("the agent service is ready", "attempts", attempt)
			}
			return nil
		} else {
			lastErr = err
		}
		if attempt == 1 {
			log.Info("waiting for the agent service", "url", cfg.AgentServiceURL)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("the agent service never became ready: %w", lastErr)
}

func startArena(
	ctx context.Context,
	cfg config.Config,
	st store.Store,
	hub *ws.Hub,
	catalog *marketdata.Catalog,
	srv *api.Server,
	log *slog.Logger,
) {
	crypto, equities := splitSymbols(cfg.ArenaSymbols, catalog)

	// Wait for the agent service before trying to build a session.
	//
	// systemd's After= orders unit *starts*, not readiness, and the agent
	// service spends several seconds importing langgraph before it listens. On
	// a fresh machine the arena lost that race and stayed down until somebody
	// noticed and restarted it — the site looked fine and simply never traded.
	// The same wait covers the agent service being restarted underneath us.
	if err := waitForAgents(ctx, cfg, log); err != nil {
		log.Error("the live arena could not start", "err", err)
		return
	}

	live, err := arena.Build(ctx, arena.SetupConfig{
		SessionID:      fmt.Sprintf("live-%d", time.Now().Unix()),
		EnginePath:     cfg.EnginePath,
		AgentURL:       cfg.AgentServiceURL,
		AgentTimeout:   cfg.AgentTimeout,
		TickInterval:   cfg.TickInterval,
		StartingCash:   cfg.StartingCash,
		LLMEveryNTicks: cfg.LLMEveryNTicks,
		CryptoSymbols:  crypto,
		EquitySymbols:  equities,
		CoinbaseWS:     cfg.CoinbaseWSURL,
		EquityBaseURL:  cfg.EquityQuoteBaseURL,
		KalshiBaseURL:  cfg.KalshiBaseURL,
		KalshiKeyID:    cfg.KalshiAPIKeyID,
		KalshiKeyPath:  cfg.KalshiPrivateKey,
		KalshiMarkets:  2,
		WebhookTimeout: 5 * time.Second,
		Logger:         log,
	}, st, hub, catalog, log)
	if err != nil {
		log.Error("the live arena could not start", "err", err)
		return
	}

	srv.Arena = live
	if err := live.Start(ctx); err != nil {
		log.Error("the live arena stopped", "err", err)
	}
}

// splitSymbols routes each configured symbol to the feed that can price it.
func splitSymbols(symbols []string, catalog *marketdata.Catalog) (crypto, equities []string) {
	for _, s := range symbols {
		inst, ok := catalog.Get(s)
		if !ok {
			continue
		}
		switch inst.Class {
		case model.ClassEquity:
			equities = append(equities, s)
		default:
			crypto = append(crypto, s)
		}
	}
	return crypto, equities
}

func levelFromEnv() slog.Level {
	switch os.Getenv("ARENA_LOG_LEVEL") {
	case "debug", "DEBUG":
		return slog.LevelDebug
	case "warn", "WARN":
		return slog.LevelWarn
	case "error", "ERROR":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// buildLiveFeeds assembles the market data one live run needs.
//
// Split by asset class because each venue has its own transport: Coinbase
// pushes over a websocket, equities are polled, and prediction markets need a
// signed client. A run that names symbols across all three gets all three.
func buildLiveFeeds(
	symbols []string,
	catalog *marketdata.Catalog,
	kalshi *marketdata.Kalshi,
	cfg config.Config,
	log *slog.Logger,
) ([]marketdata.Feed, []model.Instrument, error) {
	var crypto, equity []string
	var instruments []model.Instrument

	for _, symbol := range symbols {
		inst, ok := catalog.Get(symbol)
		if !ok {
			// Not in the catalogue: classify it the way the chart does, so a
			// symbol found through search is still runnable.
			inst = model.Instrument{Symbol: symbol, Class: marketdata.InferClass(symbol)}
		}
		switch inst.Class {
		case model.ClassCrypto:
			crypto = append(crypto, symbol)
		case model.ClassEquity:
			equity = append(equity, symbol)
		case model.ClassEvent:
			if kalshi == nil {
				return nil, nil, fmt.Errorf("%s is a prediction market, which this deployment cannot follow live", symbol)
			}
		default:
			return nil, nil, fmt.Errorf("%s is not a market this can follow live", symbol)
		}
		instruments = append(instruments, inst)
	}

	var feeds []marketdata.Feed
	if len(crypto) > 0 {
		feeds = append(feeds, marketdata.NewCoinbase(cfg.CoinbaseWSURL, crypto, log))
	}
	if len(equity) > 0 {
		feeds = append(feeds, marketdata.NewEquities(cfg.EquityQuoteBaseURL, equity, log))
	}
	if len(feeds) == 0 {
		return nil, nil, fmt.Errorf("none of those markets can be followed live")
	}
	return feeds, instruments, nil
}
