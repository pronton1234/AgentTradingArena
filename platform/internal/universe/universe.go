// Package universe names the pools an agent may choose from.
//
// The platform used to hand an agent a handful of symbols somebody had already
// picked. That makes the human the portfolio manager and the agent a rule
// engine. A universe inverts it: here are a hundred names, decide what to own.
//
// Membership comes from lists committed to this repository rather than a live
// index feed, because there is no free, reliable source for index constituents
// and a wrong ticker is worse than a missing one — it silently shrinks the
// universe and misreports what the strategy was given. Each list is dated, and
// the UI says so, so nobody mistakes a snapshot for the index itself.
package universe

import (
	"bufio"
	"embed"
	"fmt"
	"sort"
	"strings"
	"sync"
)

//go:embed lists/*.txt
var lists embed.FS

// Universe is one named pool.
type Universe struct {
	// Name is the identifier used in an API request.
	Name string `json:"name"`
	// Label is what a person reads.
	Label string `json:"label"`
	// Note is the first comment line of the list: what it is, and its limits.
	Note string `json:"note,omitempty"`
	// AsOf is when the membership was compiled, from the list's header.
	AsOf    string   `json:"as_of,omitempty"`
	Count   int      `json:"count"`
	Symbols []string `json:"symbols,omitempty"`
	// Class is what kind of market these are, for the UI.
	Class string `json:"class"`
}

var (
	once   sync.Once
	byName map[string]Universe
	order  []string
	// loadErr is kept rather than panicked on: a malformed list should fail the
	// tests, not take the platform down at start-up.
	loadErr error
)

func load() {
	byName = map[string]Universe{}

	entries, err := lists.ReadDir("lists")
	if err != nil {
		loadErr = err
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		u, err := parse(e.Name())
		if err != nil {
			loadErr = fmt.Errorf("%s: %w", e.Name(), err)
			return
		}
		byName[u.Name] = u
		order = append(order, u.Name)
	}
	sort.Slice(order, func(i, j int) bool {
		// Biggest first: the pool somebody most likely wants is the broad one.
		return byName[order[i]].Count > byName[order[j]].Count
	})
}

func parse(file string) (Universe, error) {
	body, err := lists.ReadFile("lists/" + file)
	if err != nil {
		return Universe{}, err
	}

	u := Universe{Name: strings.TrimSuffix(file, ".txt")}
	seen := map[string]bool{}

	scanner := bufio.NewScanner(strings.NewReader(string(body)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if after, ok := strings.CutPrefix(line, "#"); ok {
			comment := strings.TrimSpace(after)
			switch {
			case u.Label == "":
				u.Label = comment
			case strings.Contains(comment, "Compiled"):
				u.AsOf = strings.TrimSuffix(strings.TrimPrefix(comment, "Compiled "), ".")
				if u.Note != "" {
					u.Note += " "
				}
				u.Note += comment
			default:
				if u.Note != "" {
					u.Note += " "
				}
				u.Note += comment
			}
			continue
		}

		symbol := strings.ToUpper(line)
		// A duplicate would be counted twice and weighted twice.
		if seen[symbol] {
			return Universe{}, fmt.Errorf("%s appears more than once", symbol)
		}
		seen[symbol] = true
		u.Symbols = append(u.Symbols, symbol)
	}
	if err := scanner.Err(); err != nil {
		return Universe{}, err
	}
	if len(u.Symbols) == 0 {
		return Universe{}, fmt.Errorf("no symbols")
	}
	if u.Label == "" {
		u.Label = u.Name
	}

	u.Count = len(u.Symbols)
	u.Class = classOf(u.Symbols)
	return u, nil
}

// classOf reports what kind of market a list holds, for the UI's badge.
// Mixed lists report "mixed" rather than guessing from the first entry.
func classOf(symbols []string) string {
	crypto := 0
	for _, s := range symbols {
		if strings.Contains(s, "-") {
			crypto++
		}
	}
	switch {
	case crypto == len(symbols):
		return "crypto"
	case crypto == 0:
		return "equity"
	default:
		return "mixed"
	}
}

// Resolve returns the symbols in a named universe.
func Resolve(name string) ([]string, error) {
	once.Do(load)
	if loadErr != nil {
		return nil, loadErr
	}
	u, ok := byName[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, fmt.Errorf("no universe called %q", name)
	}
	// A copy: a caller that sorts or filters this must not edit the package's
	// own list for everybody else.
	return append([]string(nil), u.Symbols...), nil
}

// Get returns one universe's description, without its symbols.
func Get(name string) (Universe, bool) {
	once.Do(load)
	u, ok := byName[strings.ToLower(strings.TrimSpace(name))]
	u.Symbols = nil
	return u, ok
}

// List returns every universe, largest first, without their symbols.
//
// The symbol lists are omitted because the picker only needs names and counts,
// and shipping every member of every universe to draw six buttons is a hundred
// kilobytes nobody reads.
func List() []Universe {
	once.Do(load)
	out := make([]Universe, 0, len(order))
	for _, name := range order {
		u := byName[name]
		u.Symbols = nil
		out = append(out, u)
	}
	return out
}

// Err reports a problem loading the lists, for a start-up check.
func Err() error {
	once.Do(load)
	return loadErr
}
