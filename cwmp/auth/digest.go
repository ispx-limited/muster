package auth

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"
	"time"
)

// DigestParams holds parsed fields from an HTTP Digest Authorization header.
type DigestParams struct {
	Username  string
	Realm     string
	Nonce     string
	URI       string
	QOP       string
	NC        string
	CNonce    string
	Response  string
	Algorithm string
	Opaque    string
}

const (
	DigestAlgorithmMD5    = "MD5"
	DigestAlgorithmSHA256 = "SHA-256"
)

// ParseAuthorization parses an HTTP Digest Authorization header value.
//
// Only the nonce is required. It is what ties the request to a challenge
// this service issued, and Authenticate checks it before deciding
// anything else. The username and response may be empty: a CPE configured
// with no ACS username or password sends both as "", on the preemptive
// request and again in its answer to the challenge, and an AuthPolicy
// trust admission, which verifies nothing about the credential, has no
// reason to turn such a unit away before the policy sees it. Nothing that
// checks a password is loosened by this: the digest check refuses an
// empty response on its own, and a stored credential is matched by its
// username, so an empty one selects none.
//
// The error names the fields the header carried, never a value, so the
// refusal log line says what a vendor's header looks like.
func ParseAuthorization(header string) (*DigestParams, error) {
	if !strings.HasPrefix(header, "Digest ") {
		return nil, fmt.Errorf("not a Digest authorization header")
	}
	params := &DigestParams{}
	parts := header[len("Digest "):]
	var present []string
	unrecognised := 0
	for _, field := range splitFields(parts) {
		field = strings.TrimSpace(field)
		idx := strings.IndexByte(field, '=')
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(field[:idx])
		val := strings.TrimSpace(field[idx+1:])
		val = strings.Trim(val, `"`)

		switch key {
		case "username":
			params.Username = val
		case "realm":
			params.Realm = val
		case "nonce":
			params.Nonce = val
		case "uri":
			params.URI = val
		case "qop":
			params.QOP = val
		case "nc":
			params.NC = val
		case "cnonce":
			params.CNonce = val
		case "response":
			params.Response = val
		case "algorithm":
			params.Algorithm = val
		case "opaque":
			params.Opaque = val
		default:
			unrecognised++
			continue
		}
		if val == "" {
			key += "(empty)"
		}
		present = append(present, key)
	}
	if params.Nonce == "" {
		if unrecognised > 0 {
			present = append(present, fmt.Sprintf("%d unrecognised", unrecognised))
		}
		return nil, fmt.Errorf("digest header carries no nonce (fields present: %s)", strings.Join(present, ", "))
	}
	return params, nil
}

// splitFields splits a comma-separated header value, respecting quoted strings.
func splitFields(s string) []string {
	var fields []string
	var current strings.Builder
	inQuote := false
	for _, c := range s {
		switch {
		case c == '"':
			inQuote = !inQuote
			current.WriteRune(c)
		case c == ',' && !inQuote:
			fields = append(fields, current.String())
			current.Reset()
		default:
			current.WriteRune(c)
		}
	}
	if current.Len() > 0 {
		fields = append(fields, current.String())
	}
	return fields
}

// ComputeResponse computes the digest response per RFC 7616.
func ComputeResponse(algorithm, username, realm, password, method, uri, nonce, nc, cnonce, qop string) string {
	algorithm, ok := NormalizeAlgorithm(algorithm)
	if !ok {
		return ""
	}

	h, _ := hashFunc(algorithm)
	ha1 := hexHash(h, username+":"+realm+":"+password)
	ha2 := hexHash(h, method+":"+uri)
	if qop == "auth" {
		return hexHash(h, ha1+":"+nonce+":"+nc+":"+cnonce+":"+qop+":"+ha2)
	}
	// RFC 2617 compatibility (no qop).
	return hexHash(h, ha1+":"+nonce+":"+ha2)
}

// ValidateDigest validates a parsed digest response against the expected password.
// Uses constant-time comparison to prevent timing attacks.
func ValidateDigest(params *DigestParams, password, method, expectedAlgorithm string) bool {
	if params == nil {
		return false
	}

	expectedAlgorithm, ok := NormalizeAlgorithm(expectedAlgorithm)
	if !ok {
		return false
	}

	clientAlgorithm, ok := NormalizeAlgorithm(params.Algorithm)
	if !ok || clientAlgorithm != expectedAlgorithm {
		return false
	}

	expected := ComputeResponse(
		expectedAlgorithm, params.Username, params.Realm, password,
		method, params.URI, params.Nonce, params.NC, params.CNonce, params.QOP,
	)
	if expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(params.Response)) == 1
}

func NormalizeAlgorithm(algorithm string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(algorithm)) {
	case "", DigestAlgorithmMD5:
		return DigestAlgorithmMD5, true
	case DigestAlgorithmSHA256:
		return DigestAlgorithmSHA256, true
	default:
		return "", false
	}
}

func hashFunc(algorithm string) (func() hash.Hash, bool) {
	switch algorithm {
	case DigestAlgorithmSHA256:
		return sha256.New, true
	case DigestAlgorithmMD5:
		return md5.New, true
	default:
		return nil, false
	}
}

func hexHash(newHash func() hash.Hash, data string) string {
	h := newHash()
	h.Write([]byte(data))
	return hex.EncodeToString(h.Sum(nil))
}

// DigestChallenge holds parsed fields from a WWW-Authenticate Digest challenge.
type DigestChallenge struct {
	Realm     string
	Nonce     string
	QOP       string
	Algorithm string
	Opaque    string
	Stale     bool
}

// ParseDigestChallenge parses a WWW-Authenticate header value for Digest auth.
// Expects the full header value (e.g., "Digest realm=\"...\", nonce=\"...\"").
func ParseDigestChallenge(header string) (*DigestChallenge, error) {
	if !strings.HasPrefix(header, "Digest ") {
		return nil, fmt.Errorf("not a Digest challenge")
	}
	c := &DigestChallenge{}
	parts := header[len("Digest "):]
	for _, field := range splitFields(parts) {
		field = strings.TrimSpace(field)
		idx := strings.IndexByte(field, '=')
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(field[:idx])
		val := strings.TrimSpace(field[idx+1:])
		val = strings.Trim(val, `"`)

		switch key {
		case "realm":
			c.Realm = val
		case "nonce":
			c.Nonce = val
		case "qop":
			c.QOP = val
		case "algorithm":
			c.Algorithm = val
		case "opaque":
			c.Opaque = val
		case "stale":
			c.Stale = strings.EqualFold(val, "true")
		}
	}
	if c.Nonce == "" {
		return nil, fmt.Errorf("missing nonce in digest challenge")
	}
	if c.QOP != "" {
		chosen, err := chooseQOP(c.QOP)
		if err != nil {
			return nil, err
		}
		c.QOP = chosen
	}
	return c, nil
}

// chooseQOP reduces the challenge's qop to the single value the
// response will name. RFC 7616 lets a server offer a comma-separated
// list and requires the client to pick one; Sagemcom's gSOAP stack
// offers "auth,auth-int" on every connection request. Carrying the list
// through unreduced produced a response computed by the RFC 2617
// no-qop formula (ComputeResponse matches "auth" exactly) under a
// qop=auth,auth-int header no CPE accepts, so every such device
// refused every credential.
//
// auth-int is not offered back: it hashes the entity body, and there is
// no body on the GET a connection request makes. A challenge offering
// only auth-int is an error rather than a wrong answer computed
// quietly.
func chooseQOP(list string) (string, error) {
	for _, v := range strings.Split(list, ",") {
		if strings.TrimSpace(v) == "auth" {
			return "auth", nil
		}
	}
	return "", fmt.Errorf("digest challenge offers qop %q, of which none is supported", list)
}

// ComputeDigestAuth generates a full Authorization header value for HTTP Digest auth.
// It is the client side, used on a connection request, of ValidateDigest.
//
// requestURI should be the request-target path (e.g., "/path?query"), NOT the full URL.
func ComputeDigestAuth(challenge *DigestChallenge, username, password, method, requestURI string) string {
	algorithm := challenge.Algorithm
	if algorithm == "" {
		algorithm = DigestAlgorithmMD5
	}

	cnonce := generateCNonce()
	nc := "00000001"

	response := ComputeResponse(algorithm, username, challenge.Realm, password,
		method, requestURI, challenge.Nonce, nc, cnonce, challenge.QOP)

	var b strings.Builder
	b.WriteString("Digest ")
	b.WriteString(fmt.Sprintf(`username="%s"`, username))
	b.WriteString(fmt.Sprintf(`, realm="%s"`, challenge.Realm))
	b.WriteString(fmt.Sprintf(`, nonce="%s"`, challenge.Nonce))
	b.WriteString(fmt.Sprintf(`, uri="%s"`, requestURI))
	b.WriteString(fmt.Sprintf(`, response="%s"`, response))
	b.WriteString(fmt.Sprintf(`, algorithm=%s`, algorithm))

	if challenge.QOP != "" {
		b.WriteString(fmt.Sprintf(`, qop=%s`, challenge.QOP))
		b.WriteString(fmt.Sprintf(`, nc=%s`, nc))
		b.WriteString(fmt.Sprintf(`, cnonce="%s"`, cnonce))
	}
	if challenge.Opaque != "" {
		b.WriteString(fmt.Sprintf(`, opaque="%s"`, challenge.Opaque))
	}

	return b.String()
}

// generateCNonce generates a random client nonce for Digest auth.
func generateCNonce() string {
	b := make([]byte, 16)
	// crypto/rand.Read only fails if the system entropy source is
	// broken, and a client nonce that repeats is a replay risk rather
	// than a crash, so fall back to a time-seeded value instead of
	// returning an empty nonce.
	if _, err := rand.Read(b); err != nil {
		binary.BigEndian.PutUint64(b, uint64(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b)
}
