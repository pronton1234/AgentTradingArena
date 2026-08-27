// Command warm fills the bar cache for a universe.
//
// A universe is unusable until its bars are on disk: the free sources rate
// limit, so fetching five hundred symbols at backtest time would either take
// several minutes or get refused halfway. This is the one-off cost, paid
// deliberately and out of band.
//
//	make warm UNIVERSE=tech
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/pronton1234/agent-trading-arena/platform/internal/config"
	"github.com/pronton1234/agent-trading-arena/platform/internal/marketdata"
	"github.com/pronton1234/agent-trading-arena/platform/internal/universe"
)

func main() {
	name := flag.String("universe", "", "which universe to warm; omit for all")
	interval := flag.String("interval", "1d", "bar width")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(*name, *interval, log); err != nil {
		log.Error("warming failed", "err", err)
		os.Exit(1)
	}
}

func run(name, interval string, log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	// Interruptible: this takes minutes, and somebody who changes their mind
	// should get a partial cache rather than a corrupted one. Each symbol is a
	// separate file, so stopping between two of them is always safe.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	catalog := marketdata.NewCatalog()
	history := marketdata.NewHistory(cfg.DataDir, catalog, log)
	history.EquityHistoryURL = cfg.EquityQuoteBaseURL

	names := []string{name}
	if name == "" {
		names = nil
		for _, u := range universe.List() {
			names = append(names, u.Name)
		}
	}

	for _, n := range names {
		symbols, err := universe.Resolve(n)
		if err != nil {
			return err
		}
		have, missing := history.Cached(symbols, interval)
		log.Info("warming", "universe", n, "symbols", len(symbols),
			"already cached", len(have), "to fetch", len(missing))

		result := history.Warm(ctx, n, missing, interval)
		out, _ := json.MarshalIndent(result, "", "  ")
		fmt.Println(string(out))

		if ctx.Err() != nil {
			return fmt.Errorf("stopped early; run again to continue where this left off")
		}
	}
	return nil
}
