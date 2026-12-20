package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"sync"
	"time"
)

// NonceService generates and validates signed nonces for HTTP Digest authentication.
// Nonces are self-validating via HMAC so any pod with the same key can verify them.
//
// A (nonce, nc) pair is accepted once. Because every instance holding
// the key accepts the nonce, the record of what was used must be shared
// too, or a captured Authorization header replays once on each other
// instance within the TTL: UseReplayStore shares it. The in-process map
// is the record without one, and the fallback when it does not answer,
// which keeps the one-instance guarantee rather than refusing every CPE
// while the shared store is away.
type NonceService struct {
	key []byte
	ttl time.Duration

	shared ReplayStore

	mu     sync.Mutex
	replay map[string]time.Time // "nonce:nc" → expiry time
	done   chan struct{}

	// now is a function returning the current time — overridable for testing.
	now func() time.Time
}

// NewNonceService creates a NonceService with the given HMAC key and nonce TTL.
// It starts a background goroutine to clean expired replay entries.
func NewNonceService(key []byte, ttl time.Duration) *NonceService {
	ns := &NonceService{
		key:    key,
		ttl:    ttl,
		replay: make(map[string]time.Time),
		done:   make(chan struct{}),
		now:    time.Now,
	}
	go ns.reaper()
	return ns
}

// The nonce on the wire is base64url of timestamp (8 bytes) || random
// (12 bytes) || HMAC-SHA256 tag truncated to 16 bytes: 36 bytes, 48
// characters, no padding. It has to stay under 64 characters. A CPE
// copies the challenge nonce into a fixed buffer and some firmware sizes
// that buffer at 64 bytes: a Grandstream GWN7062 answered a 106-character
// hex nonce with its first 64 characters on every Inform, which fails the
// signature check and locked the unit out. RFC 2104 allows truncating an
// HMAC tag to 128 bits, and 96 random bits make a collision within the
// TTL negligible.
const (
	nonceTimestampLen = 8
	nonceRandomLen    = 12
	nonceTagLen       = 16
	nonceRawLen       = nonceTimestampLen + nonceRandomLen + nonceTagLen

	// NonceLength is the length of every nonce Generate produces, so a
	// caller can tell a truncated nonce from a forged one.
	NonceLength = 48
)

// Generate produces a signed nonce in the format described above.
func (ns *NonceService) Generate() string {
	raw := make([]byte, nonceRawLen)
	binary.BigEndian.PutUint64(raw[:nonceTimestampLen], uint64(ns.now().Unix()))
	if _, err := rand.Read(raw[nonceTimestampLen : nonceTimestampLen+nonceRandomLen]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	copy(raw[nonceTimestampLen+nonceRandomLen:], ns.computeMAC(raw[:nonceTimestampLen+nonceRandomLen]))
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Validate checks a nonce's HMAC signature, expiry, and nc replay.
// Returns (valid, stale). If stale is true, the nonce signature is valid but expired.
func (ns *NonceService) Validate(ctx context.Context, nonce, nc string) (valid bool, stale bool) {
	raw, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil || len(raw) != nonceRawLen {
		return false, false
	}
	signed, tag := raw[:nonceTimestampLen+nonceRandomLen], raw[nonceTimestampLen+nonceRandomLen:]

	// Verify HMAC signature.
	if subtle.ConstantTimeCompare(ns.computeMAC(signed), tag) != 1 {
		return false, false
	}

	// Check expiry.
	ts := time.Unix(int64(binary.BigEndian.Uint64(raw[:nonceTimestampLen])), 0)
	if ns.now().Sub(ts) > ns.ttl {
		return false, true // valid signature but expired
	}

	return ns.firstUse(ctx, nonce+":"+nc), false
}

// ReplayStore is a record of used (nonce, nc) pairs shared by every
// instance that holds the nonce key.
type ReplayStore interface {
	// FirstUse records key for ttl and reports whether it was new. An
	// error means the store could not answer, and the in-process record
	// decides instead.
	FirstUse(ctx context.Context, key string, ttl time.Duration) (bool, error)
}

// UseReplayStore shares the replay record across instances. Call before
// the service is used.
func (ns *NonceService) UseReplayStore(s ReplayStore) { ns.shared = s }

// firstUse records a (nonce, nc) pair and reports whether it was new.
func (ns *NonceService) firstUse(ctx context.Context, replayKey string) bool {
	if ns.shared != nil {
		if fresh, err := ns.shared.FirstUse(ctx, replayKey, ns.ttl); err == nil {
			return fresh
		}
	}
	ns.mu.Lock()
	defer ns.mu.Unlock()
	if _, seen := ns.replay[replayKey]; seen {
		return false
	}
	ns.replay[replayKey] = ns.now().Add(ns.ttl)
	return true
}

// Stop halts the background reaper goroutine.
func (ns *NonceService) Stop() {
	close(ns.done)
}

// computeMAC returns the truncated tag over the signed prefix of a nonce.
func (ns *NonceService) computeMAC(signed []byte) []byte {
	mac := hmac.New(sha256.New, ns.key)
	mac.Write(signed)
	return mac.Sum(nil)[:nonceTagLen]
}

func (ns *NonceService) reaper() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ns.done:
			return
		case <-ticker.C:
			ns.mu.Lock()
			now := ns.now()
			for k, expiry := range ns.replay {
				if now.After(expiry) {
					delete(ns.replay, k)
				}
			}
			ns.mu.Unlock()
		}
	}
}
