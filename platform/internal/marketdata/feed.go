package marketdata

import (
	"context"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Feed is a live source of normalized ticks.
//
// Every source — an exchange WebSocket, a polled HTTP quote endpoint, an event
// market API — implements this and nothing else. Downstream, the arena cannot
// tell them apart, which is what lets a new asset class be added without
// touching the orchestrator.
type Feed interface {
	// Name identifies the feed in logs and in the UI.
	Name() string
	// Symbols is the set this feed is responsible for.
	Symbols() []string
	// Run publishes ticks until the context is cancelled. It must return only
	// on cancellation or an unrecoverable error; transient failures are the
	// feed's own problem to retry.
	Run(ctx context.Context, out chan<- model.Tick) error
}

// send publishes a tick without blocking the feed.
//
// A slow consumer must never stall a market data reader: the next tick is more
// valuable than the one being dropped, and blocking here would eventually
// disconnect us from the exchange.
func send(ctx context.Context, out chan<- model.Tick, tick model.Tick) bool {
	select {
	case out <- tick:
		return true
	case <-ctx.Done():
		return false
	default:
		return false
	}
}
