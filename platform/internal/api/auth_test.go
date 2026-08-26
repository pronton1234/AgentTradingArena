package api

import (
	"testing"
	"time"
)

func TestAPIKeysAreUniqueAndOnlyStoredAsHashes(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		key, hash := NewAPIKey()
		if seen[key] {
			t.Fatal("duplicate API key")
		}
		seen[key] = true
		if key == hash {
			t.Fatal("the stored hash is the key itself")
		}
		if len(key) < 20 {
			t.Fatalf("key is too short to be unguessable: %q", key)
		}
		if HashAPIKey(key) != hash {
			t.Fatal("hashing the key does not reproduce the stored hash")
		}
	}
}

func TestHashingIsStableAndDistinct(t *testing.T) {
	if HashAPIKey("ata_one") != HashAPIKey("ata_one") {
		t.Error("hashing is not deterministic")
	}
	if HashAPIKey("ata_one") == HashAPIKey("ata_two") {
		t.Error("two different keys hashed the same")
	}
}

func TestRateLimiterBoundsAKeyWithinItsWindow(t *testing.T) {
	limiter := NewRateLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !limiter.Allow("k") {
			t.Fatalf("request %d should have been allowed", i+1)
		}
	}
	if limiter.Allow("k") {
		t.Error("the fourth request should have been refused")
	}
	// One noisy client must not affect anyone else.
	if !limiter.Allow("other") {
		t.Error("a different key should be unaffected")
	}
}

func TestRateLimiterResetsAfterTheWindow(t *testing.T) {
	limiter := NewRateLimiter(1, 20*time.Millisecond)
	if !limiter.Allow("k") {
		t.Fatal("first request refused")
	}
	if limiter.Allow("k") {
		t.Fatal("second request in the same window should be refused")
	}
	time.Sleep(30 * time.Millisecond)
	if !limiter.Allow("k") {
		t.Error("the window should have reset")
	}
}

func TestAZeroLimitDisablesLimiting(t *testing.T) {
	limiter := NewRateLimiter(0, time.Minute)
	for i := 0; i < 100; i++ {
		if !limiter.Allow("k") {
			t.Fatal("a zero limit should allow everything")
		}
	}
	var nilLimiter *RateLimiter
	if !nilLimiter.Allow("k") {
		t.Error("a nil limiter should allow everything")
	}
}
