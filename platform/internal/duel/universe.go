package duel

import (
	"os"
	"path/filepath"
	"sort"

	"github.com/pronton1234/agent-trading-arena/platform/internal/elo"
	"github.com/pronton1234/agent-trading-arena/platform/internal/universe"
)

// DuelSymbols is how many names a duel is fought over.
//
// One symbol made a duel a coin flip on a single stock's year. Twenty-five is
// enough that choosing well is most of the result — which is the skill being
// rated — and few enough that each name gets a meaningful share of the account.
const DuelSymbols = 25

// SectorFor maps a challenger's chosen theme to a universe.
//
// Empty means "the whole market" for that class. An unknown sector falls back
// the same way rather than erroring: a duel refused because of a typo in an
// optional field is a worse outcome than a duel fought on a broader pool.
func SectorFor(market elo.Market, sector string) string {
	known := map[string]string{
		"tech":       "tech",
		"technology": "tech",
		"energy":     "energy",
		"finance":    "finance",
		"financials": "finance",
		"healthcare": "healthcare",
		"health":     "healthcare",
		"crypto":     "crypto-majors",
	}
	if name, ok := known[sector]; ok {
		return name
	}
	if market == elo.Crypto {
		return "crypto-majors"
	}
	return "us-large-cap"
}

// drawSymbols picks the names a duel is fought over, from its seed.
//
// Deterministic and unpredictable at once, which is the whole point. Both
// agents face the identical universe, so neither can be advantaged by the
// draw; the challenger cannot foresee it, so nobody can enter an agent tuned to
// a particular set of names; and the same seed reproduces the same duel, so a
// disputed result can be re-run rather than argued about.
//
// Only symbols with bars on disk are eligible. A duel that "traded" a symbol
// with no data would silently be fought over a smaller universe than it claims.
func drawSymbols(dataDir string, market elo.Market, sector string, seed int64, want int) []string {
	members, err := universe.Resolve(SectorFor(market, sector))
	if err != nil || len(members) == 0 {
		return nil
	}

	eligible := make([]string, 0, len(members))
	for _, symbol := range members {
		if _, err := os.Stat(filepath.Join(dataDir, symbol+"-1d.csv")); err == nil {
			eligible = append(eligible, symbol)
		}
	}
	// Sorted first so the draw depends only on the seed, never on the order the
	// filesystem happened to return.
	sort.Strings(eligible)

	if len(eligible) <= want {
		return eligible
	}

	// Partial Fisher-Yates: `want` draws, not a full shuffle.
	rng := newSplitMix64(uint64(seed))
	for i := 0; i < want; i++ {
		j := i + int(rng.next()%uint64(len(eligible)-i))
		eligible[i], eligible[j] = eligible[j], eligible[i]
	}
	chosen := append([]string(nil), eligible[:want]...)
	sort.Strings(chosen)
	return chosen
}

// splitMix64 is written out rather than taken from a library.
//
// The same reason the engine's window generator is: a duel has to be
// reproducible from its seed for as long as its rating stands, and a generator
// whose output changes on a dependency bump would silently invalidate every
// stored result.
type splitMix64 struct{ state uint64 }

func newSplitMix64(seed uint64) *splitMix64 {
	r := &splitMix64{state: seed}
	// Discard one draw: the first output for a small seed is close to the seed
	// itself, and consecutive duel ids would otherwise draw similar universes.
	r.next()
	return r
}

func (r *splitMix64) next() uint64 {
	r.state += 0x9E3779B97F4A7C15
	z := r.state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}
