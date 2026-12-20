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
	cr, _ := NewConnectionRequester(time.Second, "127.0.0.0/8")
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
	cr, _ := NewConnectionRequester(100*time.Millisecond, "127.0.0.0/8")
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

	redirect := httptest.NewServer(http.RedirectHandler("http://10.0.0.1/", http.StatusFound))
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

func TestConnectionRequestToAnInternalAddressIsRefused(t *testing.T) {
	cpe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a connection request reached a loopback address")
	}))
	defer cpe.Close()
	cr, _ := NewConnectionRequester(time.Second)
	if got := cr.Request(context.Background(), cpe.URL, "", ""); got.Status != ConnectionRequestUnreachable || got.Err == nil {
		t.Errorf("loopback: %+v", got)
	}
	if got := cr.Request(context.Background(), "http://169.254.169.254/latest/", "", ""); got.Status != ConnectionRequestUnreachable {
		t.Errorf("metadata address: %+v", got)
	}
	if _, err := NewConnectionRequester(time.Second, "nonsense"); err == nil {
		t.Error("a bad allow prefix was accepted")
	}
}

func TestThrottledConnectionRequest(t *testing.T) {
	cr, _ := NewConnectionRequester(time.Second, "127.0.0.0/8")
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{{"", 5 * time.Second}, {"12", 12 * time.Second}, {"0", time.Second}, {"3600", time.Minute}} {
		cpe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.header != "" {
				w.Header().Set("Retry-After", tc.header)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		got := cr.Request(context.Background(), cpe.URL, "", "")
		cpe.Close()
		if got.Status != ConnectionRequestThrottled || got.RetryAfter != tc.want {
			t.Errorf("Retry-After %q: %+v, want %s", tc.header, got, tc.want)
		}
	}
}

func TestConnectionRequestTriesEachCredential(t *testing.T) {
	cpe := digestCPE(t, "00259E-ABC123", "new-secret")
	defer cpe.Close()
	cr, _ := NewConnectionRequester(time.Second, "127.0.0.0/8")
	got := cr.RequestWith(context.Background(), cpe.URL, []ConnectionRequestCredential{
		{Username: "00259E-ABC123", Password: "old-secret"},
		{Username: "00259E-ABC123", Password: "new-secret"},
	})
	if got.Status != ConnectionRequestAccepted || got.Credential != 1 {
		t.Errorf("rotation: %+v", got)
	}
	got = cr.RequestWith(context.Background(), cpe.URL, []ConnectionRequestCredential{{Username: "x", Password: "y"}, {Username: "x", Password: "z"}})
	if got.Status != ConnectionRequestRefused || got.Credential != -1 {
		t.Errorf("none accepted: %+v", got)
	}
}

// DigestOnly answers as Herder does: the first challenge only, Digest
// only.
func TestDigestOnly(t *testing.T) {
	basicOnly := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := r.BasicAuth(); ok {
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="cpe"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer basicOnly.Close()
	cr, _ := NewConnectionRequester(time.Second, "127.0.0.0/8")
	if got := cr.Request(context.Background(), basicOnly.URL, "u", "p"); got.Status != ConnectionRequestAccepted {
		t.Errorf("default answers Basic: %+v", got)
	}
	cr.DigestOnly = true
	if got := cr.Request(context.Background(), basicOnly.URL, "u", "p"); got.Status != ConnectionRequestRefused {
		t.Errorf("DigestOnly answered Basic: %+v", got)
	}
}
