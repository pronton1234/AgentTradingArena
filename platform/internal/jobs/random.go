package jobs

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
)

// randomSuffix returns n URL-safe random characters.
//
// crypto/rand rather than math/rand: session IDs appear in URLs, and guessable
// identifiers are how one user stumbles into another's results.
func randomSuffix(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// A failing system CSPRNG is not something to paper over with a weaker
		// source; refuse to produce a guessable id.
		panic("system randomness unavailable: " + err.Error())
	}
	s := base64.RawURLEncoding.EncodeToString(buf)
	s = strings.NewReplacer("-", "a", "_", "b").Replace(s)
	if len(s) > n {
		s = s[:n]
	}
	return s
}
