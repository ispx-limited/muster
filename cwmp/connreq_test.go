package cwmp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ispx-limited/muster/cwmp/auth"
)

// digestCPE answers connection requests as a CPE does, with a Digest
// challenge, accepting user and pass.
func digestCPE(t *testing.T, user, pass string) *httptest.Server {
	nonces := auth.NewNonceService([]byte("0123456789abcdef0123456789abcdef"), time.Minute)
	t.Cleanup(nonces.Stop)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if h == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="cpe", qop="auth", nonce="`+nonces.Generate()+`"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		p, err := auth.ParseAuthorization(h)
		if err != nil || p.Username != user || !auth.ValidateDigest(p, pass, r.Method, "MD5") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}

func TestConnectionRequest(t *testing.T) {
	cr := NewConnectionRequester(time.Second)
	ctx := context.Background()

	open := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer open.Close()
	if got := cr.Request(ctx, open.URL, "", ""); got.Status != ConnectionRequestAccepted {
		t.Errorf("no auth: %+v", got)
	}

	digest := digestCPE(t, "00259E-ABC123", "s3cret")
	defer digest.Close()
	if got := cr.Request(ctx, digest.URL+"/cr", "00259E-ABC123", "s3cret"); got.Status != ConnectionRequestAccepted || got.HTTPStatus != 204 {
		t.Errorf("digest: %+v", got)
	}
	if got := cr.Request(ctx, digest.URL+"/cr", "00259E-ABC123", "wrong"); got.Status != ConnectionRequestRefused || got.HTTPStatus != 401 {
		t.Errorf("digest, wrong password: %+v", got)
	}

	basic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); ok && u == "u" && p == "p" {
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="cpe"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer basic.Close()
	if got := cr.Request(ctx, basic.URL, "u", "p"); got.Status != ConnectionRequestAccepted {
		t.Errorf("basic: %+v", got)
	}
}

func TestConnectionRequestFailures(t *testing.T) {
	cr := NewConnectionRequester(100 * time.Millisecond)
	ctx := context.Background()

	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	if got := cr.Request(ctx, "http://"+addr+"/", "", ""); got.Status != ConnectionRequestUnreachable {
		t.Errorf("closed port: %+v", got)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	if got := cr.Request(ctx, slow.URL, "", ""); got.Status != ConnectionRequestTimeout {
		t.Errorf("slow CPE: %+v", got)
	}

	redirect := httptest.NewServer(http.RedirectHandler("http://169.254.169.254/", http.StatusFound))
	defer redirect.Close()
	if got := cr.Request(ctx, redirect.URL, "", ""); got.Status != ConnectionRequestRefused || got.HTTPStatus != http.StatusFound {
		t.Errorf("redirect must not be followed: %+v", got)
	}

	for _, bad := range []string{"", "ftp://cpe/", "file:///etc/passwd", "http://"} {
		if got := cr.Request(ctx, bad, "", ""); got.Status != ConnectionRequestRefused || got.Err == nil {
			t.Errorf("%q: %+v", bad, got)
		}
	}
}
