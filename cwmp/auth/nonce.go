package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
)

// NonceService generates and validates signed nonces for HTTP Digest authentication.
// Nonces are self-validating via HMAC so any pod with the same key can verify them.
type NonceService struct {
	key []byte
	ttl time.Duration

	mu     sync.Mutex
	replay map[string]time.Time // "nonce:nc" to expiry time
	done   chan struct{}

	// now returns the current time; tests replace it.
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

// Generate produces a signed nonce: hex(timestamp):hex(random):hex(hmac).
func (ns *NonceService) Generate() string {
	ts := make([]byte, 8)
	binary.BigEndian.PutUint64(ts, uint64(ns.now().Unix()))

	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}

	mac := ns.computeMAC(ts, random)
	return hex.EncodeToString(ts) + ":" + hex.EncodeToString(random) + ":" + hex.EncodeToString(mac)
}

// Validate checks a nonce's HMAC signature, expiry, and nc replay.
// Returns (valid, stale). If stale is true, the nonce signature is valid but expired.
func (ns *NonceService) Validate(nonce, nc string) (valid bool, stale bool) {
	parts := strings.SplitN(nonce, ":", 3)
	if len(parts) != 3 {
		return false, false
	}

	tsBytes, err := hex.DecodeString(parts[0])
	if err != nil || len(tsBytes) != 8 {
		return false, false
	}
	random, err := hex.DecodeString(parts[1])
	if err != nil || len(random) != 16 {
		return false, false
	}
	sig, err := hex.DecodeString(parts[2])
	if err != nil {
		return false, false
	}

	// Verify HMAC signature.
	expected := ns.computeMAC(tsBytes, random)
	if subtle.ConstantTimeCompare(expected, sig) != 1 {
		return false, false
	}

	// Check expiry.
	ts := time.Unix(int64(binary.BigEndian.Uint64(tsBytes)), 0)
	if ns.now().Sub(ts) > ns.ttl {
		return false, true // valid signature but expired
	}

	// Check nc replay.
	replayKey := nonce + ":" + nc
	ns.mu.Lock()
	defer ns.mu.Unlock()
	if _, seen := ns.replay[replayKey]; seen {
		return false, false
	}
	ns.replay[replayKey] = ns.now().Add(ns.ttl)
	return true, false
}

// Stop halts the background reaper goroutine.
func (ns *NonceService) Stop() {
	close(ns.done)
}

func (ns *NonceService) computeMAC(timestamp, random []byte) []byte {
	mac := hmac.New(sha256.New, ns.key)
	mac.Write(timestamp)
	mac.Write(random)
	return mac.Sum(nil)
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
