// Package llmbroker holds users' model API keys and spends them on their behalf.
//
// Agent code never sees a key. It calls ask_model() inside a container with no
// network, which reaches exactly one address — the runner's socket — which
// forwards here. The platform looks up whose agent is asking, decrypts their
// key, makes the call, and returns only the text.
//
// That indirection buys three things: a key cannot be exfiltrated by code that
// never holds it, usage can be metered and capped per agent, and a user stores
// their key once with us rather than pasting it into whatever their agent does
// with it.
package llmbroker

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

var (
	ErrNoMasterKey = errors.New("no encryption key is configured, so provider keys cannot be stored")
	ErrCiphertext  = errors.New("that stored key could not be decrypted")
)

// SecretBox encrypts provider keys at rest.
//
// AES-256-GCM: authenticated, so a tampered ciphertext fails to open rather
// than decrypting to something attacker-chosen. The nonce is random per
// message and stored alongside — GCM's requirement is that a nonce is never
// reused with the same key, and 96 random bits gives a collision probability
// that stays negligible far past any number of keys this will ever hold.
type SecretBox struct {
	aead cipher.AEAD
}

// NewSecretBox derives the encryption key from a master secret.
//
// In production the master comes from Secret Manager and never touches a disk
// or a log. It is hashed rather than used directly so that a master of any
// length yields the 32 bytes AES-256 needs, and so a short or low-entropy
// secret produces a full-width key rather than an error at start-up — the
// operator's mistake is then a weak key, which monitoring can find, rather
// than a platform that will not boot.
func NewSecretBox(master string) (*SecretBox, error) {
	if len(master) < 16 {
		return nil, fmt.Errorf("%w: it must be at least 16 characters", ErrNoMasterKey)
	}
	sum := sha256.Sum256([]byte("arena-llm-key-v1:" + master))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretBox{aead: aead}, nil
}

// Seal encrypts a provider key for storage. The result is safe to put in a
// database column and useless without the master.
func (s *SecretBox) Seal(plaintext string) (string, error) {
	if plaintext == "" {
		return "", errors.New("there is no key to store")
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := s.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.RawStdEncoding.EncodeToString(sealed), nil
}

// Open decrypts a stored key.
func (s *SecretBox) Open(ciphertext string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", ErrCiphertext
	}
	if len(raw) < s.aead.NonceSize() {
		return "", ErrCiphertext
	}
	nonce, body := raw[:s.aead.NonceSize()], raw[s.aead.NonceSize():]
	plain, err := s.aead.Open(nil, nonce, body, nil)
	if err != nil {
		// Deliberately not wrapped: whether it failed on the tag, the nonce or
		// the length is not something a caller should be able to learn.
		return "", ErrCiphertext
	}
	return string(plain), nil
}

// Fingerprint is a stable, non-reversible identifier for a key.
//
// It exists so the UI can show "the key ending 4f2a is still the one on file"
// without the platform ever returning the key, and so two accounts registering
// the same key can be noticed without comparing plaintext.
func Fingerprint(plaintext string) string {
	sum := sha256.Sum256([]byte("arena-fingerprint-v1:" + plaintext))
	return base64.RawURLEncoding.EncodeToString(sum[:8])
}

// Redact renders a key for display: the last four characters and nothing else.
func Redact(plaintext string) string {
	if len(plaintext) <= 4 {
		return "…"
	}
	return "…" + plaintext[len(plaintext)-4:]
}
