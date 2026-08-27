package marketdata

import "testing"

func names(ms []Match) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Class+":"+m.Symbol)
	}
	return out
}

// The bug: "president" matched seven stocks whose names begin with
// "Presidential", every one of them scored above every election contract, and
// the search box looked like it held no prediction markets at all.
func TestOneVenueCannotBuryAnother(t *testing.T) {
	var all []Match
	for _, s := range []string{"PDNLB", "PDNLA", "2855.TW", "58U.F", "UPCHY", "00757.TW", "00931B.TWO"} {
		all = append(all, Match{Symbol: s, Name: "Presidential Realty Corporation", Class: "equity"})
	}
	for _, s := range []string{"KXELECTIRAN", "KXTRUMPOUT27", "KXIMPEACH"} {
		all = append(all, Match{Symbol: s, Name: "Will Iran hold a presidential election?", Class: "event"})
	}

	got := rank(all, "president", 8)
	events := 0
	for _, m := range got {
		if m.Class == "event" {
			events++
		}
	}
	if events < 2 {
		t.Fatalf("only %d event results in the top 8: %v", events, names(got))
	}
}

// The other half: a query that clearly names one instrument must still lead
// with it, not be diluted for the sake of variety.
func TestAnExactTickerStillWins(t *testing.T) {
	all := []Match{
		{Symbol: "SBTC-USD", Name: "Something", Class: "crypto"},
		{Symbol: "KXBTC-26AUG", Name: "Bitcoin price range", Class: "event"},
		{Symbol: "BTC-USD", Name: "Bitcoin", Class: "crypto"},
		{Symbol: "BTC-GBP", Name: "Bitcoin", Class: "crypto"},
	}
	got := rank(all, "BTC-USD", 4)
	if got[0].Symbol != "BTC-USD" {
		t.Fatalf("first result is %q, want BTC-USD: %v", got[0].Symbol, names(got))
	}
}

func TestASingleVenueIsLeftAlone(t *testing.T) {
	all := []Match{
		{Symbol: "BTC-USD", Name: "Bitcoin", Class: "crypto"},
		{Symbol: "BTC-GBP", Name: "Bitcoin", Class: "crypto"},
		{Symbol: "BTC-EUR", Name: "Bitcoin", Class: "crypto"},
	}
	got := rank(all, "BTC", 2)
	if len(got) != 2 || got[0].Symbol != "BTC-USD" {
		t.Fatalf("single-venue ranking disturbed: %v", names(got))
	}
}

func TestResultsAreDeduplicated(t *testing.T) {
	all := []Match{
		{Symbol: "BTC-USD", Name: "Bitcoin", Class: "crypto"},
		{Symbol: "BTC-USD", Name: "Bitcoin", Class: "crypto"},
	}
	if got := rank(all, "BTC", 10); len(got) != 1 {
		t.Fatalf("duplicates survived: %v", names(got))
	}
}
