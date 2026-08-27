package marketdata

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// WarmResult is what a warming pass achieved.
type WarmResult struct {
	Universe string   `json:"universe"`
	Wanted   int      `json:"wanted"`
	Cached   int      `json:"cached"`
	Failed   []string `json:"failed,omitempty"`
	Took     string   `json:"took"`
}

// WarmPause is how long to wait between fetches.
//
// The free sources this project targets rate limit, and a universe is hundreds
// of symbols. Going slowly is the difference between a warm cache and an IP
// that gets refused for the rest of the day. It is a one-off cost: once cached,
// backtests read from disk.
const WarmPause = 400 * time.Millisecond

// RetryPause is how long to wait before a second attempt at what failed.
//
// Long, because the reason for a first failure is almost always that we asked
// too fast. Measured against the live provider: a burst of requests comes back
// 404 or 429 for symbols that fetch perfectly a minute later, including ones
// cached successfully moments before. Treating that as "this ticker does not
// exist" would leave permanent holes in a universe.
const RetryPause = 20 * time.Second

// Warm downloads and caches bars for every symbol in a list.
//
// Serial and deliberately unhurried, with one retry pass over whatever failed.
// Failures are collected rather than returned: one bad ticker in a hundred
// should not abandon the other ninety-nine, and the caller needs to know which
// are missing so a run over this universe can say so rather than quietly
// trading a subset.
func (h *History) Warm(ctx context.Context, name string, symbols []string, interval string) WarmResult {
	started := time.Now()
	out := WarmResult{Universe: name, Wanted: len(symbols)}

	failed := h.warmPass(ctx, symbols, interval, WarmPause)
	out.Cached = len(symbols) - len(failed)

	// A second pass, after a pause. Rate limiting is the usual reason a symbol
	// fails, and it clears on its own.
	if len(failed) > 0 && ctx.Err() == nil {
		h.Log.Info("retrying what did not cache", "count", len(failed), "after", RetryPause)
		select {
		case <-ctx.Done():
		case <-time.After(RetryPause):
		}
		stillFailed := h.warmPass(ctx, failed, interval, WarmPause*3)
		out.Cached = len(symbols) - len(stillFailed)
		failed = stillFailed
	}

	out.Failed = failed
	out.Took = time.Since(started).Round(time.Second).String()
	return out
}

// warmPass fetches each symbol once, returning those that did not land.
func (h *History) warmPass(ctx context.Context, symbols []string, interval string, pause time.Duration) []string {
	var failed []string
	for i, symbol := range symbols {
		if err := ctx.Err(); err != nil {
			// Everything not yet attempted counts as not cached, so the caller
			// is not told a cancelled run succeeded.
			return append(failed, symbols[i:]...)
		}
		if _, _, err := h.ResolveHistory(ctx, symbol, interval); err != nil {
			h.Log.Warn("could not cache bars", "symbol", symbol, "err", err)
			failed = append(failed, symbol)
		}

		// No pause after the last one. A symbol already on disk returns from
		// ResolveHistory immediately, so re-warming a warm universe is cheap.
		if i < len(symbols)-1 {
			select {
			case <-ctx.Done():
			case <-time.After(pause):
			}
		}
	}
	return failed
}

// Cached reports which of these symbols already have bars on disk.
//
// A backtest uses this to say how much of the universe it actually had, rather
// than trading whatever happened to be present and reporting the result as if
// it were the whole pool.
//
// Deliberately existence rather than freshness. `fresh` means "fetched in the
// last twelve hours", which is the right question before a live session and the
// wrong one here: day-old daily bars are perfectly good for a five-year
// backtest, and treating them as missing would report a warm universe as empty
// every morning.
func (h *History) Cached(symbols []string, interval string) (have, missing []string) {
	for _, symbol := range symbols {
		if _, err := os.Stat(BarsPath(h.DataDir, symbol, interval)); err == nil {
			have = append(have, symbol)
		} else {
			missing = append(missing, symbol)
		}
	}
	return have, missing
}

// BarsPath is where one symbol's bars are cached.
//
// Lives here rather than in the job queue because both the warmer and the queue
// need it, and the queue already imports this package.
func BarsPath(dataDir, symbol, interval string) string {
	return filepath.Join(dataDir, fmt.Sprintf("%s-%s.csv", symbol, interval))
}
