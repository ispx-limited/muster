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
