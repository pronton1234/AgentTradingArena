package marketdata

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

func catalogWith(t *testing.T) *Catalog {
	t.Helper()
	c := NewCatalog()
	c.Add(model.Instrument{Symbol: "BTC-USD", Class: model.ClassCrypto})
	c.Add(model.Instrument{Symbol: "AAPL", Class: model.ClassEquity})
	c.Add(model.Instrument{Symbol: "KXTEST-1", Class: model.ClassEvent})
	return c
}

// A Coinbase response: [time, low, high, open, close, volume], newest first.
func coinbaseRows(n int, endUnix int64, step int64) string {
	rows := make([]string, 0, n)
	for i := 0; i < n; i++ {
		ts := endUnix - int64(i)*step
		price := 30000.0 + float64(i)
		rows = append(rows, fmt.Sprintf("[%d,%.2f,%.2f,%.2f,%.2f,%.4f]",
			ts, price-50, price+50, price-10, price+10, 1.5))
	}
	return "[" + strings.Join(rows, ",") + "]"
}

func TestCoinbaseColumnOrderIsDecodedCorrectly(t *testing.T) {
	// [time, low, high, open, close, volume] is easy to get wrong, and wrong
	// here means every candle drawn upside down.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[[1735689600,100.0,200.0,120.0,180.0,7.5]]`)
	}))
	defer srv.Close()

	c := NewCandles(catalogWith(t))
	c.CoinbaseBaseURL = srv.URL
	set, err := c.Get(t.Context(), "BTC-USD", OneHour,
		time.Unix(1735689000, 0), time.Unix(1735693200, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Bars) != 1 {
		t.Fatalf("got %d bars", len(set.Bars))
	}
	b := set.Bars[0]
	if b.L != 100 || b.H != 200 || b.O != 120 || b.C != 180 || b.V != 7.5 {
		t.Fatalf("decoded as %+v", b)
	}
}

func TestBarsComeBackOldestFirst(t *testing.T) {
	// Coinbase returns newest first. A chart drawn from that is a scribble.
	end := time.Now().Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, coinbaseRows(50, end, 3600))
	}))
	defer srv.Close()

	c := NewCandles(catalogWith(t))
	c.CoinbaseBaseURL = srv.URL
	set, err := c.Get(t.Context(), "BTC-USD", OneHour,
		time.Now().Add(-72*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(set.Bars); i++ {
		if set.Bars[i].Ts <= set.Bars[i-1].Ts {
			t.Fatalf("bar %d is not after bar %d", i, i-1)
		}
	}
}

func TestALongWindowIsPaginatedRatherThanTruncatedSilently(t *testing.T) {
	// Coinbase caps a response at 300 bars and says nothing about it: ask for
	// more and you quietly get the most recent 300.
	var calls int
	end := time.Now().Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, coinbaseRows(300, end-int64(calls-1)*300*60, 60))
	}))
	defer srv.Close()

	c := NewCandles(catalogWith(t))
	c.CoinbaseBaseURL = srv.URL
	set, err := c.Get(t.Context(), "BTC-USD", OneMinute,
		time.Now().Add(-24*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if calls < 2 {
		t.Fatalf("a 24-hour minute window took %d request(s); it needs several", calls)
	}
	if len(set.Bars) <= 300 {
		t.Fatalf("got %d bars — pagination did not happen", len(set.Bars))
	}
}

func TestAskingForMoreHistoryThanExistsIsClampedAndDeclared(t *testing.T) {
	// A year of minute bars for a stock is not available anywhere free. The
	// honest answer is the seven days that are, labelled as truncated — not an
	// error the UI has to translate.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, yahooChartFixture(100, time.Now().Add(-3*24*time.Hour).Unix(), 60))
	}))
	defer srv.Close()

	c := NewCandles(catalogWith(t))
	c.YahooBaseURL = srv.URL
	set, err := c.Get(t.Context(), "AAPL", OneMinute,
		time.Now().AddDate(-1, 0, 0), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !set.Truncated {
		t.Fatal("a year of stock minutes was served without saying it was clamped")
	}
}

func TestCryptoMinutesAreNotClamped(t *testing.T) {
	// Coinbase really does serve a minute bar from years ago, and pretending
	// otherwise would throw away the best data on the site.
	ok, _ := Supported(model.ClassCrypto, OneMinute, time.Now().AddDate(-3, 0, 0))
	if !ok {
		t.Fatal("crypto minute history was refused")
	}
	if ok, _ := Supported(model.ClassEquity, OneMinute, time.Now().AddDate(0, 0, -30)); ok {
		t.Fatal("a 30-day stock minute request was allowed; the limit is 7 days")
	}
}

func TestEachMarketDeclaresWhatItCanServe(t *testing.T) {
	// The UI reads this to decide which timeframe buttons to show, so a button
	// that cannot work is never offered.
	crypto := ReachFor(model.ClassCrypto)
	equity := ReachFor(model.ClassEquity)
	if len(crypto) < 5 || len(equity) < 4 {
		t.Fatalf("crypto=%d equity=%d", len(crypto), len(equity))
	}
	for _, r := range crypto {
		if r.MaxDays != 0 {
			t.Errorf("crypto %s is limited to %d days", r.Interval, r.MaxDays)
		}
	}
	found := false
	for _, r := range equity {
		if r.Interval == OneMinute {
			found = true
			if r.MaxDays != 7 {
				t.Errorf("stock minute reach = %d days, want 7", r.MaxDays)
			}
		}
	}
	if !found {
		t.Error("stocks do not declare a minute reach at all")
	}
}

func TestAHolidayBarIsDroppedRatherThanInvented(t *testing.T) {
	// A gap in an equity chart is the truth. Filling it invents a price nobody
	// traded at.
	body := `{"chart":{"result":[{"timestamp":[1735689600,1735693200,1735696800],
	 "indicators":{"quote":[{"open":[10,null,12],"high":[11,null,13],
	 "low":[9,null,11],"close":[10.5,null,12.5],"volume":[100,null,120]}]}}],"error":null}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	c := NewCandles(catalogWith(t))
	c.YahooBaseURL = srv.URL
	set, err := c.Get(t.Context(), "AAPL", OneHour,
		time.Unix(1735689000, 0), time.Unix(1735700000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Bars) != 2 {
		t.Fatalf("got %d bars, want 2 (the null one dropped)", len(set.Bars))
	}
}

func TestPredictionMarketsSayTheyHaveNoBars(t *testing.T) {
	// Kalshi contracts are thin, short-lived and quoted in probability.
	// Inventing a series for them would be worse than saying so.
	c := NewCandles(catalogWith(t))
	_, err := c.Get(t.Context(), "KXTEST-1", OneDay, time.Now().Add(-24*time.Hour), time.Now())
	if err == nil {
		t.Fatal("a prediction market returned bars")
	}
}

func TestAnUnknownSymbolIsRefused(t *testing.T) {
	c := NewCandles(catalogWith(t))
	if _, err := c.Get(t.Context(), "NOTREAL", OneDay,
		time.Now().Add(-24*time.Hour), time.Now()); err == nil {
		t.Fatal("an unknown symbol returned bars")
	}
}

func TestAnAbsurdWindowIsRefusedRatherThanDownloaded(t *testing.T) {
	// The answer to "five years of minutes" is a coarser interval, not a
	// hundred-megabyte response.
	c := NewCandles(catalogWith(t))
	_, err := c.Get(t.Context(), "BTC-USD", OneMinute,
		time.Now().AddDate(-5, 0, 0), time.Now())
	if err == nil {
		t.Fatal("five years of minute bars was accepted")
	}
	if !strings.Contains(err.Error(), "wider interval") {
		t.Fatalf("the error does not suggest what to do instead: %v", err)
	}
}

func TestAnInvalidIntervalIsRefused(t *testing.T) {
	c := NewCandles(catalogWith(t))
	for _, iv := range []Interval{"", "2s", "1w", "banana"} {
		if _, err := c.Get(t.Context(), "BTC-USD", iv,
			time.Now().Add(-time.Hour), time.Now()); err == nil {
			t.Errorf("interval %q was accepted", iv)
		}
	}
}

func TestASecondRequestForTheSameWindowIsServedFromCache(t *testing.T) {
	var calls int
	end := time.Now().Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, coinbaseRows(10, end, 86400))
	}))
	defer srv.Close()

	c := NewCandles(catalogWith(t))
	c.CoinbaseBaseURL = srv.URL
	from, to := time.Now().Add(-10*24*time.Hour), time.Now()
	for i := 0; i < 3; i++ {
		if _, err := c.Get(t.Context(), "BTC-USD", OneDay, from, to); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("the provider was called %d times for one window", calls)
	}
}

func TestEveryBarSatisfiesItsOwnHighAndLow(t *testing.T) {
	// low <= open,close <= high. A bar that breaks this is either a decode bug
	// or bad data, and either way it must not reach a chart.
	end := time.Now().Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, coinbaseRows(100, end, 3600))
	}))
	defer srv.Close()

	c := NewCandles(catalogWith(t))
	c.CoinbaseBaseURL = srv.URL
	set, err := c.Get(t.Context(), "BTC-USD", OneHour,
		time.Now().Add(-100*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for i, b := range set.Bars {
		if b.L > b.O || b.L > b.C || b.H < b.O || b.H < b.C || b.L > b.H {
			t.Fatalf("bar %d is impossible: %+v", i, b)
		}
	}
}

// yahooChart builds a chart response with n bars ending at endUnix.
func yahooChartFixture(n int, endUnix, step int64) string {
	var ts, o, h, l, c, v []string
	for i := n - 1; i >= 0; i-- {
		ts = append(ts, fmt.Sprintf("%d", endUnix-int64(i)*step))
		o = append(o, "100")
		h = append(h, "101")
		l = append(l, "99")
		c = append(c, "100.5")
		v = append(v, "1000")
	}
	return fmt.Sprintf(`{"chart":{"result":[{"timestamp":[%s],"indicators":{"quote":[{"open":[%s],"high":[%s],"low":[%s],"close":[%s],"volume":[%s]}]}}],"error":null}}`,
		strings.Join(ts, ","), strings.Join(o, ","), strings.Join(h, ","),
		strings.Join(l, ","), strings.Join(c, ","), strings.Join(v, ","))
}

func TestASymbolTheCatalogHasNeverSeenIsClassifiedNotRefused(t *testing.T) {
	// The catalog holds whatever the live arena is running — four instruments.
	// Search reaches every Coinbase pair and every listed stock. Refusing
	// anything outside the catalog meant somebody could find QCOM, chart it,
	// press run, and be told it does not exist.
	cases := map[string]model.AssetClass{
		"QCOM":             model.ClassEquity,
		"BRK.B":            model.ClassEquity,
		"PEPE-USD":         model.ClassCrypto,
		"ETH-BTC":          model.ClassCrypto,
		"SOL-USDT":         model.ClassCrypto,
		"KXPRESNOMD-28-GN": model.ClassEvent,
	}
	for symbol, want := range cases {
		if got := InferClass(symbol); got != want {
			t.Errorf("InferClass(%q) = %q, want %q", symbol, got, want)
		}
	}
}

func TestTheCatalogPrefersWhatItKnowsOverAGuess(t *testing.T) {
	// A guess is a fallback, not an override: an instrument the arena is
	// actually running has a class we know for certain.
	c := NewCatalog()
	c.Add(model.Instrument{Symbol: "WEIRD-USD", Class: model.ClassEquity})
	class, err := c.ClassOf("WEIRD-USD")
	if err != nil {
		t.Fatal(err)
	}
	if class != string(model.ClassEquity) {
		t.Fatalf("class = %q; the catalog's own answer should win", class)
	}
}

func TestAnUnknownSymbolNoLongerErrors(t *testing.T) {
	c := NewCatalog()
	class, err := c.ClassOf("QCOM")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if class != string(model.ClassEquity) {
		t.Fatalf("class = %q", class)
	}
}
