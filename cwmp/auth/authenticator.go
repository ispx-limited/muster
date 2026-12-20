package auth

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/ispx-limited/muster/cwmp/inform"
)

var (
	// ErrMissing means the request carried no credential. The caller
	// challenges; it is not a failure.
	ErrMissing = errors.New("auth: no credential presented")
	// ErrStaleNonce means the digest was signed over a nonce that has
	// expired. The caller challenges again with stale=true.
	ErrStaleNonce = errors.New("auth: stale nonce")
	// ErrRefused means the credential did not admit the device.
	ErrRefused = errors.New("auth: refused")
	// ErrRateLimited means the source address or the device has spent
	// its failure budget.
	ErrRateLimited = errors.New("auth: too many failures")
	// ErrUnavailable means the credentials could not be read. It is not
	// the device's failure and spends no budget.
	ErrUnavailable = errors.New("auth: credentials unavailable")
)

// Identity is what an Inform claims about the CPE sending it. It decides
// which credentials are checked and proves nothing by itself.
type Identity struct {
	inform.DeviceID
	// EventCodes are the Inform's event codes, such as "0 BOOTSTRAP".
	EventCodes []string
}

// Proof is the credential a request presents.
type Proof interface {
	// Username is the user name presented.
	Username() string
	// Verify reports whether the request proves knowledge of password.
	// It runs in constant time for a given password length.
	Verify(password string) bool
}

// Verifier decides whether a device is admitted. It is called only
// after the request's credential has been parsed and, for Digest, its
// nonce checked.
//
// An error wrapping ErrUnavailable spends no failure budget. Any other
// error is a failure; return one wrapping ErrRefused when the device
// is simply not admitted.
type Verifier[A any] interface {
	Verify(ctx context.Context, r *http.Request, id Identity, p Proof) (A, error)
}

// Config selects the schemes offered and how Digest is run.
type Config struct {
	Realm string
	// Digest and Basic enable each scheme. Digest is challenged first,
	// since a CPE takes the first challenge it supports.
	Digest bool
	Basic  bool
	// Algorithm is the Digest algorithm, MD5 or SHA-256. Empty is MD5,
	// which is what most CPEs implement.
	Algorithm string
}

// Authenticator authenticates the request that carries an Inform.
type Authenticator[A any] struct {
	cfg      Config
	verifier Verifier[A]
	nonces   *NonceService
	limiter  *RateLimiter
}

// New returns an Authenticator. nonces is required when Digest is
// enabled. limiter may be nil to apply no failure budgets.
func New[A any](cfg Config, v Verifier[A], nonces *NonceService, limiter *RateLimiter) (*Authenticator[A], error) {
	if !cfg.Digest && !cfg.Basic {
		return nil, errors.New("auth: no scheme enabled")
	}
	if v == nil {
		return nil, errors.New("auth: no verifier")
	}
	if cfg.Digest {
		if nonces == nil {
			return nil, errors.New("auth: digest needs a nonce service")
		}
		alg, ok := NormalizeAlgorithm(cfg.Algorithm)
		if !ok {
			return nil, fmt.Errorf("auth: unsupported digest algorithm %q", cfg.Algorithm)
		}
		cfg.Algorithm = alg
	}
	return &Authenticator[A]{cfg: cfg, verifier: v, nonces: nonces, limiter: limiter}, nil
}

// Challenge writes a 401 with a WWW-Authenticate header for each
// enabled scheme. stale marks a Digest challenge that answers an expired
// nonce, so the CPE retries without asking anyone for a password.
func (a *Authenticator[A]) Challenge(w http.ResponseWriter, stale bool) {
	if a.cfg.Digest {
		header := fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s"`, a.cfg.Realm, a.nonces.Generate())
		// MD5 is the default when a challenge names no algorithm, so it is
		// left out: RDK-B's TR-069 client dereferences NULL on an unquoted
		// algorithm token and crash-loops before its first Inform.
		if a.cfg.Algorithm != DigestAlgorithmMD5 {
			header += ", algorithm=" + a.cfg.Algorithm
		}
		if stale {
			header += ", stale=true"
		}
		w.Header().Add("WWW-Authenticate", header)
	}
	if a.cfg.Basic {
		w.Header().Add("WWW-Authenticate", fmt.Sprintf(`Basic realm="%s", charset="UTF-8"`, a.cfg.Realm))
	}
	w.WriteHeader(http.StatusUnauthorized)
}

// ClientIP is the address a request came from, honouring the limiter's
// trusted proxies.
func (a *Authenticator[A]) ClientIP(r *http.Request) string {
	if a.limiter != nil {
		return a.limiter.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"))
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// Authenticate checks the request's credential for the device id names
// and returns the Verifier's admission.
func (a *Authenticator[A]) Authenticate(r *http.Request, id Identity) (A, error) {
	var zero A
	header := r.Header.Get("Authorization")
	if header == "" {
		return zero, ErrMissing
	}

	// A presented credential that fails spends budget; a check spends
	// nothing, so a fleet behind one carrier NAT address that
	// authenticates correctly is never refused for its size.
	xff := r.Header.Get("X-Forwarded-For")
	if a.limiter != nil {
		if !a.limiter.AllowIP(r.RemoteAddr, xff) || !a.limiter.AllowDevice(r.RemoteAddr, xff, id.OUI, id.SerialNumber) {
			return zero, ErrRateLimited
		}
	}
	failed := func() {
		if a.limiter != nil {
			a.limiter.RecordFailure(r.RemoteAddr, xff, id.OUI, id.SerialNumber)
		}
	}

	proof, err := a.proof(r, header)
	if err != nil {
		if !errors.Is(err, ErrStaleNonce) && !errors.Is(err, ErrMissing) {
			failed()
		}
		return zero, err
	}

	admission, err := a.verifier.Verify(r.Context(), r, id, proof)
	if err != nil {
		if !errors.Is(err, ErrUnavailable) {
			failed()
		}
		return zero, err
	}
	return admission, nil
}

func (a *Authenticator[A]) proof(r *http.Request, header string) (Proof, error) {
	scheme, _, _ := strings.Cut(header, " ")
	switch {
	case strings.EqualFold(scheme, "Digest") && a.cfg.Digest:
		params, err := ParseAuthorization(header)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrRefused, err)
		}
		valid, stale := a.nonces.Validate(r.Context(), params.Nonce, params.NC)
		if stale {
			return nil, ErrStaleNonce
		}
		if !valid {
			return nil, fmt.Errorf("%w: invalid or replayed nonce", ErrRefused)
		}
		return digestProof{params: params, method: r.Method, algorithm: a.cfg.Algorithm}, nil
	case strings.EqualFold(scheme, "Basic") && a.cfg.Basic:
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(scheme):]))
		if err != nil {
			return nil, fmt.Errorf("%w: malformed basic credential", ErrRefused)
		}
		user, pass, ok := strings.Cut(string(raw), ":")
		if !ok {
			return nil, fmt.Errorf("%w: malformed basic credential", ErrRefused)
		}
		return basicProof{username: user, password: pass}, nil
	default:
		// A scheme that is not offered is answered with the challenge for
		// the ones that are, as for no credential at all.
		return nil, ErrMissing
	}
}

// Stop stops the nonce reaper and the limiter's evictor.
func (a *Authenticator[A]) Stop() {
	if a.nonces != nil {
		a.nonces.Stop()
	}
	if a.limiter != nil {
		a.limiter.Stop()
	}
}

type digestProof struct {
	params    *DigestParams
	method    string
	algorithm string
}

func (p digestProof) Username() string { return p.params.Username }

func (p digestProof) Verify(password string) bool {
	return ValidateDigest(p.params, password, p.method, p.algorithm)
}

type basicProof struct {
	username string
	password string
}

func (p basicProof) Username() string { return p.username }

func (p basicProof) Verify(password string) bool {
	return subtle.ConstantTimeCompare([]byte(p.password), []byte(password)) == 1
}
