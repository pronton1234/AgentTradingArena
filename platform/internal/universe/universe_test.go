package universe

import (
	"strings"
	"testing"
)

// Every list must parse. A malformed one would otherwise surface as a universe
// that silently does not exist, which reads to a user as "the feature is broken"
// with nothing to go on.
func TestEveryListLoads(t *testing.T) {
	if err := Err(); err != nil {
		t.Fatalf("a universe list did not load: %v", err)
	}
	all := List()
	if len(all) < 5 {
		t.Fatalf("only %d universes", len(all))
	}
	for _, u := range all {
		if u.Count == 0 {
			t.Errorf("%s is empty", u.Name)
		}
		if u.Label == "" || u.Label == u.Name {
			t.Errorf("%s has no readable label", u.Name)
		}
		// The date is the honesty: membership drifts, and a snapshot that does
		// not say when it was taken invites being mistaken for the index.
		if u.AsOf == "" {
			t.Errorf("%s does not say when it was compiled", u.Name)
		}
		if u.Class == "" {
			t.Errorf("%s has no asset class", u.Name)
		}
	}
}

func TestListIsLargestFirst(t *testing.T) {
	all := List()
	for i := 1; i < len(all); i++ {
		if all[i-1].Count < all[i].Count {
			t.Fatalf("%s (%d) came before %s (%d)",
				all[i-1].Name, all[i-1].Count, all[i].Name, all[i].Count)
		}
	}
}

// A duplicate would be counted twice and weighted twice in any equal-weight
// construction, so it is a parse error rather than something to tolerate.
func TestSymbolsAreUniqueAndUppercase(t *testing.T) {
	for _, u := range List() {
		symbols, err := Resolve(u.Name)
		if err != nil {
			t.Fatalf("%s: %v", u.Name, err)
		}
		seen := map[string]bool{}
		for _, s := range symbols {
			if seen[s] {
				t.Errorf("%s: %s appears twice", u.Name, s)
			}
			seen[s] = true
			if s != strings.ToUpper(s) {
				t.Errorf("%s: %s is not upper case", u.Name, s)
			}
			if strings.TrimSpace(s) != s {
				t.Errorf("%s: %q has whitespace", u.Name, s)
			}
		}
		if len(symbols) != u.Count {
			t.Errorf("%s: Count says %d, Resolve returned %d", u.Name, u.Count, len(symbols))
		}
	}
}

func TestClassIsDetected(t *testing.T) {
	crypto, err := Resolve("crypto-majors")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range crypto {
		if !strings.Contains(s, "-") {
			t.Errorf("%s does not look like a crypto pair", s)
		}
	}
	if u, _ := Get("crypto-majors"); u.Class != "crypto" {
		t.Errorf("crypto-majors classed as %q", u.Class)
	}
	if u, _ := Get("tech"); u.Class != "equity" {
		t.Errorf("tech classed as %q", u.Class)
	}
}

func TestAnUnknownUniverseIsAnError(t *testing.T) {
	if _, err := Resolve("nasdaq-9000"); err == nil {
		t.Fatal("resolved a universe that does not exist")
	}
	if _, ok := Get("nasdaq-9000"); ok {
		t.Fatal("described a universe that does not exist")
	}
}

// Resolve hands out a copy. A caller that sorts its result must not reorder the
// package's own list for every later caller.
func TestResolveDoesNotShareItsSlice(t *testing.T) {
	first, err := Resolve("tech")
	if err != nil {
		t.Fatal(err)
	}
	original := first[0]
	first[0] = "MUTATED"

	second, _ := Resolve("tech")
	if second[0] != original {
		t.Fatalf("editing one caller's slice changed the package's list: %s", second[0])
	}
}

// The picker draws buttons; it does not need every member of every universe.
func TestListOmitsSymbols(t *testing.T) {
	for _, u := range List() {
		if len(u.Symbols) != 0 {
			t.Errorf("%s shipped %d symbols to a listing that only needs a count",
				u.Name, len(u.Symbols))
		}
	}
}
