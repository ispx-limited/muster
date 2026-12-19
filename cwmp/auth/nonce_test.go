package auth

import (
	"testing"
	"time"
)

func TestNonceGenerateUnique(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	n1 := ns.Generate()
	n2 := ns.Generate()
	if n1 == n2 {
		t.Error("expected unique nonces")
	}
}

func TestNonceValidateSuccess(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	nonce := ns.Generate()
	valid, stale := ns.Validate(nonce, "00000001")
	if !valid || stale {
		t.Errorf("valid=%v stale=%v, want valid=true stale=false", valid, stale)
	}
}

func TestNonceCrossInstance(t *testing.T) {
	key := []byte("shared-key")
	ns1 := NewNonceService(key, time.Minute)
	defer ns1.Stop()
	ns2 := NewNonceService(key, time.Minute)
	defer ns2.Stop()

	nonce := ns1.Generate()
	valid, stale := ns2.Validate(nonce, "00000001")
	if !valid || stale {
		t.Error("cross-instance validation should succeed with same key")
	}
}

func TestNonceWrongKey(t *testing.T) {
	ns1 := NewNonceService([]byte("key-a"), time.Minute)
	defer ns1.Stop()
	ns2 := NewNonceService([]byte("key-b"), time.Minute)
	defer ns2.Stop()

	nonce := ns1.Generate()
	valid, stale := ns2.Validate(nonce, "00000001")
	if valid || stale {
		t.Error("different key should reject nonce")
	}
}

func TestNonceExpired(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	nonce := ns.Generate()

	// Advance time past TTL
	ns.now = func() time.Time { return time.Now().Add(2 * time.Minute) }

	valid, stale := ns.Validate(nonce, "00000001")
	if valid {
		t.Error("expired nonce should not be valid")
	}
	if !stale {
		t.Error("expired nonce should be stale")
	}
}

func TestNonceTampered(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	nonce := ns.Generate()
	// Tamper with random bytes
	// A replacement that cannot equal what is there: one run in 256 the
	// generated nonce already reads "ff" at this offset, and the test
	// then validated the original and failed.
	replacement := "ff"
	if nonce[17:19] == "ff" {
		replacement = "00"
	}
	tampered := nonce[:17] + replacement + nonce[19:]
	valid, stale := ns.Validate(tampered, "00000001")
	if valid || stale {
		t.Error("tampered nonce should be rejected")
	}
}

func TestNonceReplay(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	nonce := ns.Generate()
	valid, _ := ns.Validate(nonce, "00000001")
	if !valid {
		t.Fatal("first use should be valid")
	}
	valid, _ = ns.Validate(nonce, "00000001")
	if valid {
		t.Error("replay of same nonce+nc should be rejected")
	}
	// Different nc should work
	valid, _ = ns.Validate(nonce, "00000002")
	if !valid {
		t.Error("same nonce with different nc should be valid")
	}
}

func TestNonceMalformed(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	for _, bad := range []string{"", "not-a-nonce", "aa:bb", "::::"} {
		valid, stale := ns.Validate(bad, "00000001")
		if valid || stale {
			t.Errorf("malformed nonce %q should be rejected", bad)
		}
	}
}
