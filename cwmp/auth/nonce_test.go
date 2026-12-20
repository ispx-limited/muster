package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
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
	valid, stale := ns.Validate(context.Background(), nonce, "00000001")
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
	valid, stale := ns2.Validate(context.Background(), nonce, "00000001")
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
	valid, stale := ns2.Validate(context.Background(), nonce, "00000001")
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

	valid, stale := ns.Validate(context.Background(), nonce, "00000001")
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
	raw, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil {
		t.Fatal(err)
	}
	// Flip one bit inside the random bytes: the tag no longer matches.
	raw[nonceTimestampLen] ^= 0x01
	tampered := base64.RawURLEncoding.EncodeToString(raw)
	valid, stale := ns.Validate(context.Background(), tampered, "00000001")
	if valid || stale {
		t.Error("tampered nonce should be rejected")
	}
}

// A CPE that copies the challenge nonce into a 64-byte buffer must get
// the whole nonce back to us, or every Inform it sends fails the
// signature check.
func TestNonceFitsA64ByteBuffer(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	nonce := ns.Generate()
	if len(nonce) != NonceLength {
		t.Fatalf("nonce is %d characters, want %d", len(nonce), NonceLength)
	}
	if len(nonce) >= 64 {
		t.Fatalf("nonce is %d characters, which a 64-byte buffer truncates", len(nonce))
	}
}

func TestNonceReplay(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	nonce := ns.Generate()
	valid, _ := ns.Validate(context.Background(), nonce, "00000001")
	if !valid {
		t.Fatal("first use should be valid")
	}
	valid, _ = ns.Validate(context.Background(), nonce, "00000001")
	if valid {
		t.Error("replay of same nonce+nc should be rejected")
	}
	// Different nc should work
	valid, _ = ns.Validate(context.Background(), nonce, "00000002")
	if !valid {
		t.Error("same nonce with different nc should be valid")
	}
}

// memReplay is a shared replay record; failing makes it not answer.
type memReplay struct {
	mu      sync.Mutex
	seen    map[string]time.Duration
	failing bool
}

func (m *memReplay) FirstUse(_ context.Context, key string, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failing {
		return false, errors.New("store away")
	}
	if _, ok := m.seen[key]; ok {
		return false, nil
	}
	m.seen[key] = ttl
	return true, nil
}

// Two instances sharing the key both accept its nonces, so they must
// share the replay record: a pair used on one is refused on the other.
func TestNonceReplayRefusedOnTheOtherInstance(t *testing.T) {
	shared := &memReplay{seen: map[string]time.Duration{}}
	key := []byte("shared-key")
	a := NewNonceService(key, time.Minute)
	defer a.Stop()
	a.UseReplayStore(shared)
	b := NewNonceService(key, time.Minute)
	defer b.Stop()
	b.UseReplayStore(shared)

	nonce := a.Generate()
	if valid, _ := a.Validate(context.Background(), nonce, "00000001"); !valid {
		t.Fatal("first use should be valid")
	}
	if valid, _ := b.Validate(context.Background(), nonce, "00000001"); valid {
		t.Fatal("replay on the other instance should be refused")
	}
	if valid, _ := b.Validate(context.Background(), nonce, "00000002"); !valid {
		t.Fatal("the next nc on the other instance should be valid")
	}
	if ttl := shared.seen[nonce+":00000001"]; ttl != time.Minute {
		t.Fatalf("replay record TTL = %s, want the nonce TTL", ttl)
	}
}

// A shared record that does not answer falls back to the instance's own:
// a replay to the same instance is still refused, and a CPE is not.
func TestNonceReplayFallsBackWithoutTheSharedRecord(t *testing.T) {
	ns := NewNonceService([]byte("k"), time.Minute)
	defer ns.Stop()
	ns.UseReplayStore(&memReplay{failing: true})

	nonce := ns.Generate()
	if valid, _ := ns.Validate(context.Background(), nonce, "00000001"); !valid {
		t.Fatal("first use should be valid without the shared record")
	}
	if valid, _ := ns.Validate(context.Background(), nonce, "00000001"); valid {
		t.Fatal("replay to the same instance should be refused without the shared record")
	}
}

func TestNonceMalformed(t *testing.T) {
	ns := NewNonceService([]byte("test-key"), time.Minute)
	defer ns.Stop()

	truncated := ns.Generate()[:32]
	for _, bad := range []string{"", "not-a-nonce", "aa:bb", "::::", truncated, "000000006aa76043:ce4f2c6b1947177160349140b083645a:dfef4d68dce1d1"} {
		valid, stale := ns.Validate(context.Background(), bad, "00000001")
		if valid || stale {
			t.Errorf("malformed nonce %q should be rejected", bad)
		}
	}
}
