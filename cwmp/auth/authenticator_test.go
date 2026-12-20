package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ispx-limited/muster/cwmp/inform"
)

type memStore map[string]Credential

func (m memStore) DeviceCredential(_ context.Context, id string) (Credential, error) {
	c, ok := m[id]
	if !ok {
		return Credential{}, ErrNoCredential
	}
	return c, nil
}

type failingStore struct{}

func (failingStore) DeviceCredential(context.Context, string) (Credential, error) {
	return Credential{}, errors.New("disk on fire")
}

var testID = Identity{DeviceID: inform.DeviceID{OUI: "00259E", ProductClass: "Router", SerialNumber: "ABC123"}}

const testDeviceID = "00259E-Router-ABC123"

func newTestAuth(t *testing.T, cfg Config, store CredentialStore, limiter *RateLimiter) *Authenticator[string] {
	t.Helper()
	if cfg.Realm == "" {
		cfg.Realm = "muster"
	}
	nonces := NewNonceService([]byte("test-key-0123456789abcdef"), time.Minute)
	a, err := New[string](cfg, StoreVerifier{Store: store}, nonces, limiter)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(a.Stop)
	return a
}

// digestRequest answers a fresh challenge from a with username and
// password, as a CPE would.
func digestRequest(t *testing.T, a *Authenticator[string], username, password string) *http.Request {
	t.Helper()
	rec := httptest.NewRecorder()
	a.Challenge(rec, false)
	challenge, err := ParseDigestChallenge(rec.Header().Get("WWW-Authenticate"))
	if err != nil {
		t.Fatalf("ParseDigestChallenge: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set("Authorization", ComputeDigestAuth(challenge, username, password, http.MethodPost, "/"))
	return r
}

func TestAuthenticateDigest(t *testing.T) {
	store := memStore{testDeviceID: {Username: "cpe", Password: "s3cret"}}
	for _, alg := range []string{"", DigestAlgorithmSHA256} {
		a := newTestAuth(t, Config{Digest: true, Algorithm: alg}, store, nil)

		got, err := a.Authenticate(digestRequest(t, a, "cpe", "s3cret"), testID)
		if err != nil || got != testDeviceID {
			t.Errorf("algorithm %q: right password: got %q, %v", alg, got, err)
		}
		if _, err := a.Authenticate(digestRequest(t, a, "cpe", "wrong"), testID); !errors.Is(err, ErrRefused) {
			t.Errorf("algorithm %q: wrong password: err = %v, want ErrRefused", alg, err)
		}
		if _, err := a.Authenticate(digestRequest(t, a, "other", "s3cret"), testID); !errors.Is(err, ErrRefused) {
			t.Errorf("algorithm %q: wrong user: err = %v, want ErrRefused", alg, err)
		}
	}
}

func TestAuthenticateRefusesReplay(t *testing.T) {
	a := newTestAuth(t, Config{Digest: true}, memStore{testDeviceID: {Username: "cpe", Password: "pw"}}, nil)
	r := digestRequest(t, a, "cpe", "pw")
	if _, err := a.Authenticate(r, testID); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if _, err := a.Authenticate(r, testID); !errors.Is(err, ErrRefused) {
		t.Errorf("replay: err = %v, want ErrRefused", err)
	}
}

func TestAuthenticateStaleNonce(t *testing.T) {
	a := newTestAuth(t, Config{Digest: true}, memStore{testDeviceID: {Username: "cpe", Password: "pw"}}, nil)
	r := digestRequest(t, a, "cpe", "pw")
	a.nonces.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if _, err := a.Authenticate(r, testID); !errors.Is(err, ErrStaleNonce) {
		t.Errorf("err = %v, want ErrStaleNonce", err)
	}
	rec := httptest.NewRecorder()
	a.Challenge(rec, true)
	if c, _ := ParseDigestChallenge(rec.Header().Get("WWW-Authenticate")); c == nil || !c.Stale {
		t.Errorf("stale challenge = %q", rec.Header().Get("WWW-Authenticate"))
	}
}

func TestAuthenticateMissing(t *testing.T) {
	a := newTestAuth(t, Config{Digest: true}, memStore{}, nil)
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if _, err := a.Authenticate(r, testID); !errors.Is(err, ErrMissing) {
		t.Errorf("no header: err = %v, want ErrMissing", err)
	}
	r.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("cpe:pw")))
	if _, err := a.Authenticate(r, testID); !errors.Is(err, ErrMissing) {
		t.Errorf("basic when not offered: err = %v, want ErrMissing", err)
	}
}

func TestAuthenticateBasic(t *testing.T) {
	a := newTestAuth(t, Config{Basic: true}, memStore{testDeviceID: {Username: "cpe", Password: "pw"}}, nil)
	basic := func(user, pass string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.SetBasicAuth(user, pass)
		return r
	}
	if got, err := a.Authenticate(basic("cpe", "pw"), testID); err != nil || got != testDeviceID {
		t.Errorf("right password: got %q, %v", got, err)
	}
	if _, err := a.Authenticate(basic("cpe", "nope"), testID); !errors.Is(err, ErrRefused) {
		t.Errorf("wrong password: err = %v", err)
	}
}

func TestChallengeOffersDigestFirst(t *testing.T) {
	a := newTestAuth(t, Config{Digest: true, Basic: true}, memStore{}, nil)
	rec := httptest.NewRecorder()
	a.Challenge(rec, false)
	got := rec.Header().Values("WWW-Authenticate")
	if rec.Code != http.StatusUnauthorized || len(got) != 2 || got[0][:7] != "Digest " || got[1][:6] != "Basic " {
		t.Errorf("code %d, challenges %q", rec.Code, got)
	}
}

func TestFailuresSpendBudgetSuccessesDoNot(t *testing.T) {
	store := memStore{testDeviceID: {Username: "cpe", Password: "pw"}}
	limiter := NewRateLimiter(2, 0, nil)
	a := newTestAuth(t, Config{Digest: true}, store, limiter)

	for i := 0; i < 10; i++ {
		if _, err := a.Authenticate(digestRequest(t, a, "cpe", "pw"), testID); err != nil {
			t.Fatalf("success %d: %v", i, err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := a.Authenticate(digestRequest(t, a, "cpe", "bad"), testID); !errors.Is(err, ErrRefused) {
			t.Fatalf("failure %d: err = %v", i, err)
		}
	}
	if _, err := a.Authenticate(digestRequest(t, a, "cpe", "pw"), testID); !errors.Is(err, ErrRateLimited) {
		t.Errorf("after budget spent: err = %v, want ErrRateLimited", err)
	}
}

func TestUnavailableStoreSpendsNoBudget(t *testing.T) {
	limiter := NewRateLimiter(1, 0, nil)
	a := newTestAuth(t, Config{Digest: true}, failingStore{}, limiter)
	for i := 0; i < 3; i++ {
		if _, err := a.Authenticate(digestRequest(t, a, "cpe", "pw"), testID); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("attempt %d: err = %v, want ErrUnavailable", i, err)
		}
	}
}

func TestNewRefusesBadConfig(t *testing.T) {
	nonces := NewNonceService([]byte("k"), time.Minute)
	defer nonces.Stop()
	v := StoreVerifier{Store: memStore{}}
	if _, err := New[string](Config{}, v, nonces, nil); err == nil {
		t.Error("no scheme: want an error")
	}
	if _, err := New[string](Config{Digest: true}, v, nil, nil); err == nil {
		t.Error("digest without nonces: want an error")
	}
	if _, err := New[string](Config{Digest: true, Algorithm: "SHA-1"}, v, nonces, nil); err == nil {
		t.Error("unsupported algorithm: want an error")
	}
}

// RDK-B's TR-069 client crashes on an unquoted algorithm token, so MD5,
// the default, is not named.
func TestChallengeNamesOnlyANonDefaultAlgorithm(t *testing.T) {
	for alg, want := range map[string]bool{"": false, "MD5": false, DigestAlgorithmSHA256: true} {
		a := newTestAuth(t, Config{Digest: true, Algorithm: alg}, memStore{}, nil)
		rec := httptest.NewRecorder()
		a.Challenge(rec, false)
		h := rec.Header().Get("WWW-Authenticate")
		if got := strings.Contains(h, "algorithm="); got != want {
			t.Errorf("algorithm %q: challenge %q", alg, h)
		}
		if c, err := ParseDigestChallenge(h); err != nil || len(c.Nonce) != NonceLength {
			t.Errorf("algorithm %q: nonce %v, %v; want %d characters", alg, c, err, NonceLength)
		}
	}
}
