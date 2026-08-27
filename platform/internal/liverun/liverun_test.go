package liverun

import (
	"strings"
	"testing"
	"time"
)

func TestRequestNormalisesSymbols(t *testing.T) {
	r := Request{Symbols: []string{" btc-usd ", "BTC-USD", "aapl", ""}}
	if err := r.Normalise(); err != nil {
		t.Fatal(err)
	}
	// Upper-cased, trimmed, de-duplicated, blanks dropped.
	if len(r.Symbols) != 2 || r.Symbols[0] != "BTC-USD" || r.Symbols[1] != "AAPL" {
		t.Fatalf("symbols = %v", r.Symbols)
	}
	if r.Tick != DefaultTick {
		t.Errorf("tick = %v, want the default %v", r.Tick, DefaultTick)
	}
}

func TestRequestRefusesAnEmptyOrOversizedBasket(t *testing.T) {
	empty := Request{Symbols: []string{"  ", ""}}
	if err := empty.Normalise(); err != ErrNoInstrument {
		t.Errorf("empty basket: %v", err)
	}

	tooMany := Request{Symbols: []string{"A", "B", "C", "D", "E", "F"}}
	if err := tooMany.Normalise(); err == nil {
		t.Error("accepted more than the limit")
	}

	atLimit := Request{Symbols: []string{"A", "B", "C", "D", "E"}}
	if err := atLimit.Normalise(); err != nil {
		t.Errorf("refused exactly the limit: %v", err)
	}
}

// The tick rate is the cost dial. Below a minute the expense is real and the
// benefit is not; above fifteen minutes it stops feeling live.
func TestTickRateIsBounded(t *testing.T) {
	for _, ok := range []time.Duration{MinTick, 5 * time.Minute, MaxTick} {
		r := Request{Symbols: []string{"BTC-USD"}, Tick: ok}
		if err := r.Normalise(); err != nil {
			t.Errorf("%v was refused: %v", ok, err)
		}
	}
	for _, bad := range []time.Duration{time.Second, 30 * time.Second, time.Hour, 24 * time.Hour} {
		r := Request{Symbols: []string{"BTC-USD"}, Tick: bad}
		if err := r.Normalise(); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestTickRefusalNamesTheRange(t *testing.T) {
	r := Request{Symbols: []string{"BTC-USD"}, Tick: time.Hour}
	err := r.Normalise()
	if err == nil {
		t.Fatal("no error")
	}
	if !strings.Contains(err.Error(), MinTick.String()) || !strings.Contains(err.Error(), MaxTick.String()) {
		t.Errorf("the message does not say what is allowed: %v", err)
	}
}

// A run that outlived its week would keep costing money for an agent nobody has
// looked at, which is the failure mode the cap exists to prevent.
func TestTheDurationCapIsAWeek(t *testing.T) {
	if MaxDuration != 7*24*time.Hour {
		t.Fatalf("MaxDuration = %v, want 7 days", MaxDuration)
	}
}

func TestUnavailableWithoutAnEngineOrSandbox(t *testing.T) {
	cases := map[string]Options{
		"no engine":  {SandboxURL: "http://sandbox"},
		"no sandbox": {EnginePath: "/usr/bin/arena-engine"},
		"neither":    {},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			if err := New(nil, opts).Available(); err == nil {
				t.Fatal("reported itself as available")
			}
		})
	}

	ready := New(nil, Options{EnginePath: "/usr/bin/arena-engine", SandboxURL: "http://sandbox"})
	if err := ready.Available(); err != nil {
		t.Errorf("a configured service reported %v", err)
	}
}

// Two runs sharing an id would mix two people's positions together.
func TestRunIDsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 500 {
		id := newRunID()
		if seen[id] {
			t.Fatalf("duplicate run id %q", id)
		}
		seen[id] = true
		if !strings.HasPrefix(id, "live-") {
			t.Fatalf("id %q is not recognisable as a live run", id)
		}
	}
}
