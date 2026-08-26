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
	"syscall"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/api"
	"github.com/pronton1234/agent-trading-arena/platform/internal/config"
	"github.com/pronton1234/agent-trading-arena/platform/internal/engineproc"
	"github.com/pronton1234/agent-trading-arena/platform/internal/jobs"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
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
		Logger:       log,
	})
	queue.Start(ctx)
	defer queue.Stop()
	log.Info("backtest queue started", "workers", cfg.MaxBacktestJobs)

	srv := &api.Server{
		Store:       st,
		Queue:       queue,
		Catalog:     catalog,
		Log:         log,
		AgentURL:    cfg.AgentServiceURL,
		CORSOrigins: cfg.CORSOrigins,
		Version:     version,
		Started:     time.Now(),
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
