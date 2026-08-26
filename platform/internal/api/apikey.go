package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// NewAPIKey mints an agent owner's key and returns (key, hash).
//
// Only the hash is stored. SHA-256 is the right primitive here rather than a
// password hash: the key is 256 bits of system randomness, so there is no
// dictionary to attack and no need for the deliberate slowness that would cost
// a lookup on every authenticated request.
func NewAPIKey() (key, hash string) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic("system randomness unavailable: " + err.Error())
	}
	key = "ata_" + base64.RawURLEncoding.EncodeToString(buf)
	return key, HashAPIKey(key)
}

func HashAPIKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
