package marketdata

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// chartWith builds a chart response in the shape Yahoo returns.
//
// Generated rather than pasted so it can be long enough to clear the minimum
// the fetcher insists on — a handful of bars is not a history, and the guard
// that says so is the point.
func chartWith(bars int, holidayAt int) string {
	var ts, open, high, low, close, volume []string
	for i := 0; i < bars; i++ {
		ts = append(ts, fmt.Sprintf("%d", 1704067200+int64(i)*86400))
		if i == holidayAt {
			// A holiday or a halt leaves nulls across the row.
			open, high, low, close, volume =
				append(open, "null"), append(high, "null"), append(low, "null"),
				append(close, "null"), append(volume, "null")
			continue
		}
		price := 100.0 + float64(i)*0.5
		open = append(open, fmt.Sprintf("%.2f", price))
		high = append(high, fmt.Sprintf("%.2f", price+1))
		low = append(low, fmt.Sprintf("%.2f", price-1))
		close = append(close, fmt.Sprintf("%.2f", price+0.25))
		volume = append(volume, "1000000")
	}
	return fmt.Sprintf(`{"chart":{"result":[{"timestamp":[%s],
	 "indicators":{"quote":[{"open":[%s],"high":[%s],"low":[%s],"close":[%s],"volume":[%s]}]}}],
	 "error":null}}`,
		strings.Join(ts, ","), strings.Join(open, ","), strings.Join(high, ","),
		strings.Join(low, ","), strings.Join(close, ","), strings.Join(volume, ","))
}

func TestAHolidayBarIsDroppedRatherThanCarried(t *testing.T) {
	// A bar with no close is not a bar, and carrying one through puts a hole
	// in every indicator that touches it.
	dest := filepath.Join(t.TempDir(), "AAPL-1d.csv")
	if err := writeEquityCSVForTest(chartWith(100, 7), dest); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(dest)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")

	if lines[0] != "Date,Open,High,Low,Close,Volume" {
		t.Fatalf("header = %q", lines[0])
	}
	if len(lines) != 100 { // header plus 99 usable bars out of 100
		t.Fatalf("got %d lines, want 100", len(lines))
	}
	for _, line := range lines[1:] {
		if strings.Contains(line, "null") || strings.Contains(line, ",,") {
			t.Fatalf("a hole survived into the CSV: %q", line)
		}
	}
}

func TestTheDateColumnIsTheFormatTheEngineReads(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "AAPL-1d.csv")
	if err := writeEquityCSVForTest(chartWith(80, -1), dest); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(dest)
	first := strings.Split(strings.Split(string(raw), "\n")[1], ",")[0]
	if len(first) != 10 || first[4] != '-' || first[7] != '-' {
		t.Fatalf("date = %q, want YYYY-MM-DD", first)
	}
}

func TestAnEmptyOrBrokenResponseIsAnErrorNotAnEmptyFile(t *testing.T) {
	// The failure this replaced looked like a broken symbol rather than a dead
	// source, which cost an hour of looking in the wrong place.
	dir := t.TempDir()
	for name, body := range map[string]string{
		"not json":     `<!DOCTYPE html><html>bot check</html>`,
		"no result":    `{"chart":{"result":[],"error":null}}`,
		"no quotes":    `{"chart":{"result":[{"timestamp":[1],"indicators":{"quote":[]}}]}}`,
		"too few bars": `{"chart":{"result":[{"timestamp":[1704067200],"indicators":{"quote":[{"open":[1],"high":[1],"low":[1],"close":[1],"volume":[1]}]}}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			dest := filepath.Join(dir, name+".csv")
			if err := writeEquityCSVForTest(body, dest); err == nil {
				t.Fatal("expected an error")
			}
			if _, err := os.Stat(dest); err == nil {
				t.Fatal("a file was written despite the failure")
			}
		})
	}
}

func TestIntradayEquityBarsAreRefusedRatherThanFaked(t *testing.T) {
	// Silently substituting daily bars into an hourly backtest would make the
	// result meaningless in a way nobody would notice.
	h := NewHistory(t.TempDir(), nil, nil)
	err := h.fetchEquity(t.Context(), "AAPL", "1h", filepath.Join(t.TempDir(), "x.csv"))
	if err == nil || !strings.Contains(err.Error(), "daily") {
		t.Fatalf("err = %v", err)
	}
}

func writeEquityCSVForTest(body, dest string) error {
	return writeEquityCSV([]byte(body), dest, "AAPL")
}
