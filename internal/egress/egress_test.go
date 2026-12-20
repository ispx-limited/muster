package egress

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func addrs(s ...string) []netip.Addr {
	out := make([]netip.Addr, 0, len(s))
	for _, x := range s {
		out = append(out, netip.MustParseAddr(x))
	}
	return out
}

func TestCheck_RefusesTheClassesNobodyTalksTo(t *testing.T) {
	p := &Policy{protected: map[string]struct{}{}}
	for _, a := range []string{"127.0.0.1", "::1", "169.254.169.254", "fe80::1", "0.0.0.0", "224.0.0.1", "255.255.255.255", "::ffff:127.0.0.1"} {
		if err := p.Check("x", addrs(a)); !errors.Is(err, ErrDenied) {
			t.Errorf("%s: err = %v, want ErrDenied", a, err)
		}
	}
	for _, a := range []string{"10.4.20.1", "172.17.0.5", "192.168.1.1", "100.64.0.1", "8.8.8.8", "2001:db8::1"} {
		if err := p.Check("x", addrs(a)); err != nil {
			t.Errorf("%s: unexpected refusal %v", a, err)
		}
	}
	// One refused address among several refuses the host.
	if err := p.Check("x", addrs("8.8.8.8", "127.0.0.1")); !errors.Is(err, ErrDenied) {
		t.Errorf("mixed: err = %v", err)
	}
}

func TestProtect_RefusesTheDeploymentsOwnServices(t *testing.T) {
	p := &Policy{protected: map[string]struct{}{}}
	p.Protect("nats://nats:4222", "postgres://u:p@pgbouncer:6432/muster", "redis:6379", "http://ClickHouse:8123", "", "::garbage")
	for _, h := range []string{"nats", "pgbouncer", "redis", "clickhouse", "CLICKHOUSE"} {
		if err := p.Check(h, addrs("172.18.0.9")); !errors.Is(err, ErrDenied) {
			t.Errorf("%s: err = %v, want ErrDenied", h, err)
		}
	}
	if err := p.Check("oss.example.net", addrs("172.18.0.9")); err != nil {
		t.Errorf("unprotected host refused: %v", err)
	}
}

func TestAllowList_OverridesAClassRule(t *testing.T) {
	p := &Policy{protected: map[string]struct{}{}, allow: []netip.Prefix{netip.MustParsePrefix("169.254.10.0/24")}}
	if err := p.Check("x", addrs("169.254.10.7")); err != nil {
		t.Errorf("allowed prefix refused: %v", err)
	}
	if err := p.Check("x", addrs("169.254.169.254")); !errors.Is(err, ErrDenied) {
		t.Errorf("metadata address not refused: %v", err)
	}
}

// The live check: a loopback receiver is refused by the default policy
// at dial time and reached by the permissive one, and a redirect from
// a permitted host is not followed.
func TestClient_EnforcesAtDialAndStopsAtRedirects(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	strict := (&Policy{protected: map[string]struct{}{}}).Client(2 * time.Second)
	_, err := strict.Get(srv.URL)
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("loopback through the strict client: err = %v, want ErrDenied", err)
	}
	if hits != 0 {
		t.Fatalf("the receiver was reached %d times before the check", hits)
	}

	open := Permissive().Client(2 * time.Second)
	resp, err := open.Get(srv.URL + "/redirect")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || hits != 1 {
		t.Fatalf("redirect followed: status %d, hits %d", resp.StatusCode, hits)
	}
}

func TestDialContext_RefusesALiteralMetadataAddress(t *testing.T) {
	p := &Policy{protected: map[string]struct{}{}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := p.DialContext(ctx, "tcp", "169.254.169.254:80"); !errors.Is(err, ErrDenied) {
		t.Fatalf("err = %v, want ErrDenied", err)
	}
}

func TestNew(t *testing.T) {
	p, err := New("127.0.0.0/8", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Check("x", addrs("127.0.0.1")); err != nil {
		t.Errorf("allowed loopback refused: %v", err)
	}
	if err := Default().Check("x", addrs("127.0.0.1")); !errors.Is(err, ErrDenied) {
		t.Errorf("default allowed loopback: %v", err)
	}
	if _, err := New("not a prefix"); err == nil {
		t.Error("a bad prefix was accepted")
	}
}
