package marketdata

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

var eventKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

const marketBody = `{"market":{
  "ticker":"KXPRESPERSON-28-JVAN","event_ticker":"KXPRESPERSON-28",
  "title":"Who will win the next presidential election?","subtitle":":: Republican",
  "yes_sub_title":"J.D. Vance","yes_bid_dollars":"0.2100","yes_ask_dollars":"0.2200",
  "last_price_dollars":"0.2200","volume_fp":"3889384.32","volume_24h_fp":"111293.56",
  "open_interest_fp":"2326728.24","open_time":"2025-05-10T14:00:00Z",
  "close_time":"2029-11-07T15:00:00Z","status":"active",
  "rules_primary":"If J.D. Vance is the next person inaugurated as President, then Yes."}}`

const eventBody = `{"event":{"title":"2028 U.S. Presidential Election winner?","category":"Elections",
  "markets":[
    {"ticker":"KXPRESPERSON-28-JVAN","yes_sub_title":"J.D. Vance","last_price_dollars":"0.2200"},
    {"ticker":"KXPRESPERSON-28-GNEWS","yes_sub_title":"Gavin Newsom","last_price_dollars":"0.0860","volume_fp":"3592786.90"},
    {"ticker":"KXPRESPERSON-28-AOCA","yes_sub_title":"Alexandria Ocasio-Cortez","last_price_dollars":"0.1400"},
    {"ticker":"KXMVE-BUNDLE","yes_sub_title":"a shard","last_price_dollars":"0.5","is_provisional":true}]}}`

func eventServer(t *testing.T, market, event string) *Kalshi {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/markets/"):
			_, _ = io.WriteString(w, market)
		case strings.Contains(r.URL.Path, "/events/"):
			if event == "" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, event)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return NewKalshi(srv.URL, "id", eventKey(), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestEventDetailDescribesTheQuestionNotJustThePrice(t *testing.T) {
	k := eventServer(t, marketBody, eventBody)

	m, err := k.EventDetail(context.Background(), "KXPRESPERSON-28-JVAN")
	if err != nil {
		t.Fatal(err)
	}
	if m.EventTitle != "2028 U.S. Presidential Election winner?" {
		t.Errorf("event title = %q", m.EventTitle)
	}
	if m.Question != "Who will win the next presidential election?" {
		t.Errorf("question = %q", m.Question)
	}
	if m.Outcome != "J.D. Vance" {
		t.Errorf("outcome = %q", m.Outcome)
	}
	if m.Category != "Elections" {
		t.Errorf("category = %q", m.Category)
	}
	if m.Rules == "" {
		t.Error("no resolution rules, which is the text that decides who was right")
	}
	if m.YesBid != 0.21 || m.YesAsk != 0.22 || m.Last != 0.22 {
		t.Errorf("quotes = %v/%v last %v", m.YesBid, m.YesAsk, m.Last)
	}
	if m.OpenInterest != 2326728.24 {
		t.Errorf("open interest = %v", m.OpenInterest)
	}
	if m.OpensAt == 0 || m.ClosesAt == 0 {
		t.Error("the contract has no lifetime")
	}
}

// The other outcomes are most of the answer, and reading a field of runners
// means reading it in order.
func TestSiblingsAreOrderedByProbabilityAndExcludeThisOne(t *testing.T) {
	k := eventServer(t, marketBody, eventBody)

	m, err := k.EventDetail(context.Background(), "KXPRESPERSON-28-JVAN")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Siblings) != 2 {
		t.Fatalf("got %d siblings: %+v", len(m.Siblings), m.Siblings)
	}
	if m.Siblings[0].Outcome != "Alexandria Ocasio-Cortez" {
		t.Errorf("first sibling is %q, want the most likely", m.Siblings[0].Outcome)
	}
	for _, s := range m.Siblings {
		if s.Ticker == "KXPRESPERSON-28-JVAN" {
			t.Error("the contract being viewed is listed as its own sibling")
		}
		if strings.HasPrefix(s.Ticker, "KXMVE") {
			t.Error("a combination shard leaked into the outcomes")
		}
	}
}

// Losing the siblings is not a reason to show nothing: the contract itself is
// still worth looking at.
func TestASiblingFailureStillReturnsTheContract(t *testing.T) {
	k := eventServer(t, marketBody, "")

	m, err := k.EventDetail(context.Background(), "KXPRESPERSON-28-JVAN")
	if err != nil {
		t.Fatalf("a failed event lookup took the whole contract with it: %v", err)
	}
	if m.Outcome != "J.D. Vance" || m.Last != 0.22 {
		t.Errorf("the contract itself was lost: %+v", m)
	}
	// It falls back to the contract's own question rather than showing nothing.
	if m.EventTitle == "" {
		t.Error("no headline at all")
	}
}

func TestAnUnconfiguredKalshiSaysSo(t *testing.T) {
	var k *Kalshi
	if _, err := k.EventDetail(context.Background(), "KXANY"); err == nil {
		t.Fatal("described a market with no credentials")
	}
}
