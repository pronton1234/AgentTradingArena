package risk

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The Rust implementation runs the same file. Both passing is the contract.
type vectorFile struct {
	DefaultLimits json.RawMessage `json:"default_limits"`
	DefaultState  json.RawMessage `json:"default_state"`
	DefaultOrder  json.RawMessage `json:"default_order"`
	Vectors       []struct {
		Name   string          `json:"name"`
		Limits json.RawMessage `json:"limits"`
		State  json.RawMessage `json:"state"`
		Order  json.RawMessage `json:"order"`
		Expect string          `json:"expect"`
		Halt   bool            `json:"halt"`
	} `json:"vectors"`
}

// merge applies a sparse override object onto a base object, field by field.
func merge(t *testing.T, base, over json.RawMessage) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(base, &m); err != nil {
		t.Fatalf("base: %v", err)
	}
	if len(over) > 0 {
		var o map[string]any
		if err := json.Unmarshal(over, &o); err != nil {
			t.Fatalf("override: %v", err)
		}
		for k, v := range o {
			m[k] = v
		}
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("remarshal: %v", err)
	}
	return out
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	path := filepath.Join("..", "..", "..", "schemas", "fixtures", "risk_vectors.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	var f vectorFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	return f
}

func TestEveryGoldenVectorProducesTheExpectedVerdict(t *testing.T) {
	f := loadVectors(t)
	if len(f.Vectors) == 0 {
		t.Fatal("fixture has no vectors")
	}

	for _, v := range f.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			var limits Limits
			if err := json.Unmarshal(merge(t, f.DefaultLimits, v.Limits), &limits); err != nil {
				t.Fatalf("limits: %v", err)
			}
			var state State
			if err := json.Unmarshal(merge(t, f.DefaultState, v.State), &state); err != nil {
				t.Fatalf("state: %v", err)
			}
			var order Order
			if err := json.Unmarshal(merge(t, f.DefaultOrder, v.Order), &order); err != nil {
				t.Fatalf("order: %v", err)
			}

			got := Check(limits, state, order)
			if got.Code != v.Expect {
				t.Errorf("expected %q, got %q (%s)", v.Expect, got.Code, got.Detail)
			}
			if got.Halt != v.Halt {
				t.Errorf("expected halt=%v, got halt=%v", v.Halt, got.Halt)
			}
		})
	}
}

func TestTheFixtureCoversEveryCodeThisImplementationCanEmit(t *testing.T) {
	f := loadVectors(t)
	covered := map[string]bool{}
	for _, v := range f.Vectors {
		covered[v.Expect] = true
	}
	for _, code := range []string{
		"allow", "halted", "max_drawdown", "symbol_not_allowed", "market_closed",
		"invalid_qty", "no_price", "invalid_limit", "price_collar", "order_rate",
		"order_notional", "short_not_allowed", "position_notional", "gross_exposure",
	} {
		if !covered[code] {
			t.Errorf("risk_vectors.json has no vector producing %q", code)
		}
	}
}

func TestTheDrawdownSwitchCanBeEvaluatedWithoutAnOrder(t *testing.T) {
	// The case that matters: an agent that blew up and then went quiet.
	l := Limits{MaxDrawdownFrac: 0.30}
	if _, halted := CheckDrawdown(l, State{PeakEquity: 100000, Equity: 60000}); !halted {
		t.Error("a 40% drawdown should halt")
	}
	if _, halted := CheckDrawdown(l, State{PeakEquity: 100000, Equity: 95000}); halted {
		t.Error("a 5% drawdown should not halt")
	}
	if _, halted := CheckDrawdown(Limits{}, State{PeakEquity: 100000, Equity: 0}); halted {
		t.Error("a zero limit disables the switch")
	}
}

func TestDefaultLimitsScaleWithStartingCapital(t *testing.T) {
	l := DefaultLimits(50000, []string{"BTC-USD"})
	if l.MaxPositionNotional != 25000 {
		t.Errorf("position cap = %v, want 25000", l.MaxPositionNotional)
	}
	if l.MaxOrderNotional != 12500 {
		t.Errorf("order cap = %v, want 12500", l.MaxOrderNotional)
	}
}
