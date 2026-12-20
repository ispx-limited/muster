package auth

import (
	"strings"
	"testing"
)

func TestParseAuthorization(t *testing.T) {
	header := `Digest username="admin", realm="Herder", nonce="abc123", uri="/cwmp", qop=auth, nc=00000001, cnonce="xyz", response="deadbeef", algorithm=MD5`
	params, err := ParseAuthorization(header)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.Username != "admin" {
		t.Errorf("username = %q", params.Username)
	}
	if params.Realm != "Herder" {
		t.Errorf("realm = %q", params.Realm)
	}
	if params.Nonce != "abc123" {
		t.Errorf("nonce = %q", params.Nonce)
	}
	if params.URI != "/cwmp" {
		t.Errorf("uri = %q", params.URI)
	}
	if params.QOP != "auth" {
		t.Errorf("qop = %q", params.QOP)
	}
	if params.NC != "00000001" {
		t.Errorf("nc = %q", params.NC)
	}
	if params.CNonce != "xyz" {
		t.Errorf("cnonce = %q", params.CNonce)
	}
	if params.Response != "deadbeef" {
		t.Errorf("response = %q", params.Response)
	}
	if params.Algorithm != "MD5" {
		t.Errorf("algorithm = %q", params.Algorithm)
	}
}

func TestParseAuthorizationNotDigest(t *testing.T) {
	_, err := ParseAuthorization("Basic dXNlcjpwYXNz")
	if err == nil {
		t.Fatal("expected error for non-Digest header")
	}
}

func TestParseAuthorizationMissingFields(t *testing.T) {
	_, err := ParseAuthorization(`Digest realm="test"`)
	if err == nil {
		t.Fatal("expected error for missing required fields")
	}
}

func TestComputeResponseMD5(t *testing.T) {
	// RFC 2617 example values
	username := "Mufasa"
	realm := "testrealm@host.com"
	password := "Circle Of Life"
	method := "GET"
	uri := "/dir/index.html"
	nonce := "dcd98b7102dd2f0e8b11d0f600bfb0c093"
	nc := "00000001"
	cnonce := "0a4f113b"
	qop := "auth"

	got := ComputeResponse("MD5", username, realm, password, method, uri, nonce, nc, cnonce, qop)
	expected := "6629fae49393a05397450978507c4ef1"
	if got != expected {
		t.Errorf("MD5 digest = %q, want %q", got, expected)
	}
}

func TestComputeResponseSHA256(t *testing.T) {
	// Compute a known SHA-256 digest and verify round-trip
	username := "user"
	realm := "realm"
	password := "pass"
	method := "POST"
	uri := "/cwmp"
	nonce := "testnonce"
	nc := "00000001"
	cnonce := "testcnonce"
	qop := "auth"

	resp := ComputeResponse("SHA-256", username, realm, password, method, uri, nonce, nc, cnonce, qop)
	if resp == "" {
		t.Fatal("expected non-empty response")
	}
	// Compute again to verify determinism
	resp2 := ComputeResponse("SHA-256", username, realm, password, method, uri, nonce, nc, cnonce, qop)
	if resp != resp2 {
		t.Error("SHA-256 digest not deterministic")
	}
}

func TestComputeResponseNoQOP(t *testing.T) {
	// Without qop, uses simpler RFC 2069 format
	resp := ComputeResponse("MD5", "user", "realm", "pass", "GET", "/", "nonce", "", "", "")
	if resp == "" {
		t.Fatal("expected non-empty response")
	}
}

func TestValidateDigest(t *testing.T) {
	password := "secret"
	params := &DigestParams{
		Username:  "admin",
		Realm:     "Herder",
		Nonce:     "testnonce",
		URI:       "/cwmp",
		QOP:       "auth",
		NC:        "00000001",
		CNonce:    "clientnonce",
		Algorithm: "MD5",
	}
	params.Response = ComputeResponse(
		params.Algorithm, params.Username, params.Realm, password,
		"POST", params.URI, params.Nonce, params.NC, params.CNonce, params.QOP,
	)

	if !ValidateDigest(params, password, "POST", "MD5") {
		t.Error("expected valid digest")
	}
	if ValidateDigest(params, "wrong-password", "POST", "MD5") {
		t.Error("expected invalid digest with wrong password")
	}
}

func TestValidateDigestSHA256(t *testing.T) {
	password := "secret"
	params := &DigestParams{
		Username:  "admin",
		Realm:     "Herder",
		Nonce:     "testnonce",
		URI:       "/cwmp",
		QOP:       "auth",
		NC:        "00000001",
		CNonce:    "clientnonce",
		Algorithm: "SHA-256",
	}
	params.Response = ComputeResponse(
		params.Algorithm, params.Username, params.Realm, password,
		"POST", params.URI, params.Nonce, params.NC, params.CNonce, params.QOP,
	)

	if !ValidateDigest(params, password, "POST", "SHA-256") {
		t.Error("expected valid digest with SHA-256")
	}
}

func TestValidateDigestRejectsAlgorithmMismatch(t *testing.T) {
	password := "secret"
	params := &DigestParams{
		Username:  "admin",
		Realm:     "Herder",
		Nonce:     "testnonce",
		URI:       "/cwmp",
		QOP:       "auth",
		NC:        "00000001",
		CNonce:    "clientnonce",
		Algorithm: "MD5",
	}
	params.Response = ComputeResponse(
		params.Algorithm, params.Username, params.Realm, password,
		"POST", params.URI, params.Nonce, params.NC, params.CNonce, params.QOP,
	)

	if ValidateDigest(params, password, "POST", "SHA-256") {
		t.Error("expected digest validation to reject a mismatched algorithm")
	}
}

func TestValidateDigestRejectsUnknownAlgorithm(t *testing.T) {
	params := &DigestParams{
		Username:  "admin",
		Realm:     "Herder",
		Nonce:     "testnonce",
		URI:       "/cwmp",
		QOP:       "auth",
		NC:        "00000001",
		CNonce:    "clientnonce",
		Algorithm: "SHA-512",
		Response:  "deadbeef",
	}

	if ValidateDigest(params, "secret", "POST", "MD5") {
		t.Error("expected digest validation to reject unknown algorithms")
	}
}

func TestSplitFieldsQuotedComma(t *testing.T) {
	// Comma inside quotes should not split
	fields := splitFields(`username="a,b", realm="test"`)
	if len(fields) != 2 {
		t.Fatalf("got %d fields, want 2: %v", len(fields), fields)
	}
}

func TestParseDigestChallenge(t *testing.T) {
	t.Run("with qop", func(t *testing.T) {
		header := `Digest realm="CPE", nonce="abc123", qop="auth", algorithm=MD5, opaque="xyz"`
		c, err := ParseDigestChallenge(header)
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if c.Realm != "CPE" {
			t.Errorf("realm = %q", c.Realm)
		}
		if c.Nonce != "abc123" {
			t.Errorf("nonce = %q", c.Nonce)
		}
		if c.QOP != "auth" {
			t.Errorf("qop = %q", c.QOP)
		}
		if c.Algorithm != "MD5" {
			t.Errorf("algorithm = %q", c.Algorithm)
		}
		if c.Opaque != "xyz" {
			t.Errorf("opaque = %q", c.Opaque)
		}
	})

	t.Run("without qop", func(t *testing.T) {
		header := `Digest realm="device", nonce="n1"`
		c, err := ParseDigestChallenge(header)
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if c.QOP != "" {
			t.Errorf("qop should be empty, got %q", c.QOP)
		}
	})

	t.Run("stale=true", func(t *testing.T) {
		header := `Digest realm="r", nonce="n2", stale=true`
		c, err := ParseDigestChallenge(header)
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if !c.Stale {
			t.Error("stale should be true")
		}
	})

	t.Run("missing nonce", func(t *testing.T) {
		_, err := ParseDigestChallenge(`Digest realm="r"`)
		if err == nil {
			t.Error("expected error for missing nonce")
		}
	})

	t.Run("not digest", func(t *testing.T) {
		_, err := ParseDigestChallenge(`Basic realm="r"`)
		if err == nil {
			t.Error("expected error for non-Digest")
		}
	})
}

// The challenge a Sagemcom gSOAP stack sends on every connection
// request. Reducing the list to "auth" is what makes the response
// computable and the header one the CPE will accept.
func TestParseDigestChallenge_QOPList(t *testing.T) {
	const sagemcom = `Digest algorithm=MD5, realm="Sagemcom TR-069", qop="auth,auth-int", nonce="6ab41642ca5735a723d5", opaque="b764d6b1"`
	c, err := ParseDigestChallenge(sagemcom)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if c.QOP != "auth" {
		t.Errorf("qop: got %q, want auth", c.QOP)
	}

	header := ComputeDigestAuth(c, "ECFC2F-FAST5598-N724341A2033340", "pw", "GET", "/hJbwnwrIQMTeeQrt")
	if strings.Contains(header, "auth-int") {
		t.Errorf("header must name a single qop: %s", header)
	}
	want := ComputeResponse("MD5", "ECFC2F-FAST5598-N724341A2033340", c.Realm, "pw",
		"GET", "/hJbwnwrIQMTeeQrt", c.Nonce, "00000001", cnonceOf(t, header), "auth")
	if !strings.Contains(header, `response="`+want+`"`) {
		t.Error("response was not computed under the qop=auth formula")
	}
}

func TestParseDigestChallenge_UnsupportedQOP(t *testing.T) {
	_, err := ParseDigestChallenge(`Digest realm="r", nonce="n", qop="auth-int"`)
	if err == nil {
		t.Fatal("expected an error rather than a quietly wrong response")
	}
}

// cnonceOf pulls the generated cnonce back out of the header so the
// expected response can be computed against it.
func cnonceOf(t *testing.T, header string) string {
	t.Helper()
	_, rest, ok := strings.Cut(header, `cnonce="`)
	if !ok {
		t.Fatalf("no cnonce in %s", header)
	}
	v, _, ok := strings.Cut(rest, `"`)
	if !ok {
		t.Fatalf("unterminated cnonce in %s", header)
	}
	return v
}

func TestComputeDigestAuth(t *testing.T) {
	t.Run("with qop", func(t *testing.T) {
		c := &DigestChallenge{
			Realm: "CPE", Nonce: "abc123", QOP: "auth", Algorithm: "MD5", Opaque: "xyz",
		}
		header := ComputeDigestAuth(c, "admin", "secret", "GET", "/cpe-request")

		if !strings.HasPrefix(header, "Digest ") {
			t.Error("should start with 'Digest '")
		}
		if !strings.Contains(header, `username="admin"`) {
			t.Error("missing username")
		}
		if !strings.Contains(header, `uri="/cpe-request"`) {
			t.Error("missing uri (should be request-target, not full URL)")
		}
		if !strings.Contains(header, `qop=auth`) {
			t.Error("missing qop")
		}
		if !strings.Contains(header, `nc=00000001`) {
			t.Error("missing nc")
		}
		if !strings.Contains(header, `cnonce=`) {
			t.Error("missing cnonce")
		}
		if !strings.Contains(header, `opaque="xyz"`) {
			t.Error("missing opaque")
		}
		if !strings.Contains(header, `response="`) {
			t.Error("missing response")
		}
	})

	t.Run("without qop", func(t *testing.T) {
		c := &DigestChallenge{
			Realm: "device", Nonce: "n1",
		}
		header := ComputeDigestAuth(c, "user", "pass", "GET", "/")

		if strings.Contains(header, "qop=") {
			t.Error("should not contain qop when challenge has no qop")
		}
		if strings.Contains(header, "cnonce=") {
			t.Error("should not contain cnonce when no qop")
		}
	})

	t.Run("default algorithm MD5", func(t *testing.T) {
		c := &DigestChallenge{Realm: "r", Nonce: "n"}
		header := ComputeDigestAuth(c, "u", "p", "GET", "/")

		if !strings.Contains(header, "algorithm=MD5") {
			t.Error("should default to MD5")
		}
	})
}

// A CPE configured with no ACS username or password sends both fields
// empty. The header still names the challenge it answers, so it parses;
// what the empty fields can and cannot admit is decided by the callers.
func TestParseAuthorizationEmptyCredentialFields(t *testing.T) {
	params, err := ParseAuthorization(`Digest username="", realm="Herder", nonce="abc123", uri="/cwmp", response="", algorithm=MD5`)
	if err != nil {
		t.Fatalf("empty username and response must parse: %v", err)
	}
	if params.Username != "" || params.Response != "" || params.Nonce != "abc123" || params.URI != "/cwmp" {
		t.Fatalf("parsed = %+v", params)
	}
}

// A header with no nonce answers no challenge of ours. The error lists the
// fields it did carry, marking empty ones, and counts fields it does not
// know rather than echoing their names, so nothing a device chose reaches
// the log.
func TestParseAuthorizationNoNonceNamesTheFields(t *testing.T) {
	_, err := ParseAuthorization(`Digest username="", realm="Herder", uri="/cwmp", response="00", vendor="x", other=y`)
	if err == nil {
		t.Fatal("expected an error for a header without a nonce")
	}
	want := `digest header carries no nonce (fields present: username(empty), realm, uri, response, 2 unrecognised)`
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}

// An empty response proves no password, whatever the stored one is.
func TestValidateDigestRejectsEmptyResponse(t *testing.T) {
	params := &DigestParams{
		Username: "", Realm: "Herder", Nonce: "abc123", URI: "/cwmp", Response: "", Algorithm: "MD5",
	}
	for _, password := range []string{"", "secret"} {
		if ValidateDigest(params, password, "POST", "MD5") {
			t.Fatalf("an empty response validated against password %q", password)
		}
	}
}
