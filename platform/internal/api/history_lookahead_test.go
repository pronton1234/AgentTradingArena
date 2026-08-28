package api

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A CSV in the shape the engine caches: one daily bar per line.
func barsFile(t *testing.T, days int) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "TEST-1d.csv")

	body := "Date,Open,High,Low,Close,Volume\n"
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range days {
		d := start.AddDate(0, 0, i)
		price := 100.0 + float64(i)
		body += fmt.Sprintf("%s,%.2f,%.2f,%.2f,%.2f,%d\n",
			d.Format("2006-01-02"), price, price+1, price-1, price, 1000+i)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The test that protects every number on this platform.
//
// If a history callback ever returns a bar at or after the moment being
// decided, the agent is reading the future. Nothing crashes and nothing looks
// wrong: backtests simply get better, ratings rise, and every result the
// platform has ever reported becomes a lie in the agent's favour.
func TestHistoryNeverReturnsTheFutureOrThePresent(t *testing.T) {
	path := barsFile(t, 100)
	// The 50th bar: 2025-02-19.
	asOf := time.Date(2025, 2, 19, 0, 0, 0, 0, time.UTC).UnixNano()

	bars, err := readBarsBefore(path, asOf, 400)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) == 0 {
		t.Fatal("returned nothing at all")
	}

	for _, b := range bars {
		if b.Ts >= asOf {
			t.Fatalf("returned a bar at %s, which is at or after the decision at %s",
				time.Unix(0, b.Ts).UTC().Format("2006-01-02"),
				time.Unix(0, asOf).UTC().Format("2006-01-02"))
		}
	}

	// Strictly before, not "up to and including". A bar stamped exactly at the
	// decision is the bar being decided on: its close has not happened yet.
	last := bars[len(bars)-1]
	if last.Ts == asOf {
		t.Fatal("returned the bar being decided on")
	}
	wantLast := time.Date(2025, 2, 18, 0, 0, 0, 0, time.UTC).UnixNano()
	if last.Ts != wantLast {
		t.Fatalf("last bar is %s, want the day before the decision",
			time.Unix(0, last.Ts).UTC().Format("2006-01-02"))
	}
}

// Walking forward, each decision must see strictly more history than the last
// and never more than it should. This is the shape a backtest actually uses.
func TestEachDecisionSeesOnlyItsOwnPast(t *testing.T) {
	path := barsFile(t, 200)
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	previous := 0
	for day := 10; day < 60; day += 7 {
		asOf := start.AddDate(0, 0, day).UnixNano()
		bars, err := readBarsBefore(path, asOf, 400)
		if err != nil {
			t.Fatal(err)
		}
		if len(bars) != day {
			t.Fatalf("at day %d saw %d bars, want %d", day, len(bars), day)
		}
		if len(bars) <= previous {
			t.Fatalf("history did not grow between decisions: %d then %d", previous, len(bars))
		}
		previous = len(bars)

		for _, b := range bars {
			if b.Ts >= asOf {
				t.Fatalf("day %d leaked a future bar", day)
			}
		}
	}
}

// "Now" is the one default that would silently return the future during a
// backtest, so a missing as_of has to be refused rather than guessed.
func TestAMissingAsOfReturnsNothing(t *testing.T) {
	path := barsFile(t, 50)
	for _, asOf := range []int64{0, -1} {
		bars, err := readBarsBefore(path, asOf, 400)
		if err != nil {
			t.Fatal(err)
		}
		if len(bars) != 0 {
			t.Fatalf("as_of %d returned %d bars", asOf, len(bars))
		}
	}
}

func TestTheBarLimitIsTheMostRecentOnes(t *testing.T) {
	path := barsFile(t, 200)
	asOf := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano()

	bars, err := readBarsBefore(path, asOf, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 30 {
		t.Fatalf("asked for 30, got %d", len(bars))
	}
	// The newest thirty, not the oldest: a strategy reads recent history.
	wantLast := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 199).UnixNano()
	if bars[len(bars)-1].Ts != wantLast {
		t.Fatal("the limit kept the oldest bars rather than the newest")
	}
}

func TestAMissingFileIsNotACrash(t *testing.T) {
	if _, err := readBarsBefore(filepath.Join(t.TempDir(), "nope.csv"), 1, 10); err == nil {
		t.Fatal("a missing file was reported as success")
	}
}

func TestMalformedRowsAreSkippedNotFatal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "X-1d.csv")
	body := "Date,Open,High,Low,Close,Volume\n" +
		"2025-01-01,100,101,99,100,1000\n" +
		"not-a-date,1,2,3,4,5\n" +
		"2025-01-02,nonsense,101,99,100,1000\n" +
		"2025-01-03,102,103,101,102,1200\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	bars, err := readBarsBefore(path, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano(), 400)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 {
		t.Fatalf("got %d usable bars from a file with two good rows", len(bars))
	}
}
