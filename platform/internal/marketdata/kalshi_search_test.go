package marketdata

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// eventsServer stands in for Kalshi's /events listing, paginated, and counts
// how many times the whole book was walked.
func eventsServer(t *testing.T, pages int, walks *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/events") {
			http.NotFound(w, r)
			return
		}
		page := 0
		if c := r.URL.Query().Get("cursor"); c != "" {
			_, _ = fmt.Sscanf(c, "p%d", &page)
		} else {
			walks.Add(1)
		}

		var b strings.Builder
		b.WriteString(`{"events":[{"event_ticker":"E","title":"Election ` + fmt.Sprint(page) + `","markets":[`)
		b.WriteString(fmt.Sprintf(
			`{"ticker":"KXPRES-%d","title":"Who will win the next presidential election?","yes_sub_title":"Candidate %d","close_time":"2028-11-07T05:00:00Z"}`,
			page, page))
		b.WriteString(`]}]`)
		if page+1 < pages {
			b.WriteString(fmt.Sprintf(`,"cursor":"p%d"`, page+1))
		}
		b.WriteString("}")
		_, _ = io.WriteString(w, b.String())
	}))
	t.Cleanup(srv.Close)
	return srv
}

// testKey is generated once for the package: RSA keygen is slow enough that
// doing it per test would dominate the run.
var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

func testKalshi(t *testing.T, url string) *Kalshi {
	t.Helper()
	// A real key, so these exercise the same signing path production does.
	return NewKalshi(url, "test-key-id", testKey(), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// A nil key used to reach rsa.SignPSS and take the process with it.
func TestASignedRequestWithoutAKeyIsAnErrorNotACrash(t *testing.T) {
	k := NewKalshi("https://example.invalid", "id", nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got := k.SearchOpen(context.Background(), "president"); len(got) != 0 {
		t.Fatalf("returned %d results with no key", len(got))
	}
}

// The bug this replaced: the old search walked two pages and stopped at the
// first twenty hits, so whether a contract was findable depended on where it
// sat in an unordered listing. "fed" worked and "president" did not.
func TestSearchFindsContractsDeepInTheBook(t *testing.T) {
	var walks atomic.Int32
	srv := eventsServer(t, 40, &walks)
	k := testKalshi(t, srv.URL)

	got := k.SearchOpen(context.Background(), "candidate 37")
	if len(got) == 0 {
		t.Fatal("a contract 37 pages deep was not found")
	}
	if got[0].Symbol != "KXPRES-37" {
		t.Fatalf("found %q", got[0].Symbol)
	}
}

func TestSearchMatchesTitleNotJustTicker(t *testing.T) {
	var walks atomic.Int32
	srv := eventsServer(t, 3, &walks)
	k := testKalshi(t, srv.URL)

	// Nothing in the ticker says "presidential"; the title does.
	if got := k.SearchOpen(context.Background(), "presidential"); len(got) == 0 {
		t.Fatal("a title-only match was missed")
	}
}

// The whole point of the index: typing is not walking.
func TestSearchWalksTheBookOnceForManyQueries(t *testing.T) {
	var walks atomic.Int32
	srv := eventsServer(t, 5, &walks)
	k := testKalshi(t, srv.URL)

	for _, term := range []string{"pres", "presi", "presid", "candidate", "election"} {
		k.SearchOpen(context.Background(), term)
	}
	if n := walks.Load(); n != 1 {
		t.Fatalf("walked the book %d times for five searches, want 1", n)
	}
}

// Start-up warming and a first search must not both walk the book.
func TestConcurrentFirstSearchesWalkOnce(t *testing.T) {
	var walks atomic.Int32
	srv := eventsServer(t, 5, &walks)
	k := testKalshi(t, srv.URL)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k.SearchOpen(context.Background(), "president")
		}()
	}
	wg.Wait()

	if n := walks.Load(); n != 1 {
		t.Fatalf("walked the book %d times concurrently, want 1", n)
	}
}

func TestSearchRanksExactTickersFirst(t *testing.T) {
	var walks atomic.Int32
	srv := eventsServer(t, 6, &walks)
	k := testKalshi(t, srv.URL)

	got := k.SearchOpen(context.Background(), "KXPRES-3")
	if len(got) == 0 {
		t.Fatal("no results")
	}
	if got[0].Symbol != "KXPRES-3" {
		t.Fatalf("first result is %q, want the exact ticker", got[0].Symbol)
	}
}

// A failed refresh must not replace a working index with an empty one.
func TestAFailedRefreshKeepsTheOldIndex(t *testing.T) {
	var walks atomic.Int32
	var down atomic.Bool
	inner := eventsServer(t, 3, &walks)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, inner.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	}))
	defer srv.Close()

	k := testKalshi(t, srv.URL)
	if len(k.SearchOpen(context.Background(), "president")) == 0 {
		t.Fatal("nothing found while healthy")
	}

	down.Store(true)
	// Force the index stale so the next call tries to refresh.
	k.mu.Lock()
	k.indexFetched = time.Now().Add(-2 * indexTTL)
	k.mu.Unlock()

	if len(k.SearchOpen(context.Background(), "president")) == 0 {
		t.Fatal("a failed refresh emptied a working index")
	}
}

func TestSearchIgnoresCombinationShards(t *testing.T) {
	var walks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		walks.Add(1)
		_, _ = io.WriteString(w, `{"events":[{"event_ticker":"E","title":"T","markets":[
			{"ticker":"KXMVE-BUNDLE","title":"a synthetic bundle of president markets"},
			{"ticker":"KXREAL-1","title":"a real president market"},
			{"ticker":"KXPROV-1","title":"a provisional president market","is_provisional":true}]}]}`)
	}))
	defer srv.Close()

	k := testKalshi(t, srv.URL)
	got := k.SearchOpen(context.Background(), "president")
	if len(got) != 1 || got[0].Symbol != "KXREAL-1" {
		t.Fatalf("got %+v; shards and provisional markets should be skipped", got)
	}
}

func TestEmptyTermFindsNothing(t *testing.T) {
	var walks atomic.Int32
	srv := eventsServer(t, 2, &walks)
	k := testKalshi(t, srv.URL)

	if got := k.SearchOpen(context.Background(), "   "); len(got) != 0 {
		t.Fatalf("an empty search returned %d results", len(got))
	}
	if walks.Load() != 0 {
		t.Error("an empty search still walked the book")
	}
}
