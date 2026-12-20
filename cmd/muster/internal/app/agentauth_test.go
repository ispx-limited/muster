package app

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ispx-limited/muster/cmd/muster/internal/store"
	"github.com/ispx-limited/muster/usp"
)

func TestAgentAuth(t *testing.T) {
	st, _ := store.Open("", nil)
	defer st.Close()
	ctx := context.Background()
	cert := &x509.Certificate{Raw: []byte("a certificate")}
	sum := sha256.Sum256(cert.Raw)
	st.SetUSPCredential(ctx, "os::A-1", store.USPCredential{Password: "pw"})
	st.SetUSPCredential(ctx, "os::A-2", store.USPCredential{CertificateFingerprint: hex.EncodeToString(sum[:])})
	st.SetUSPCredential(ctx, "os::A-3", store.USPCredential{Password: "pw", CertificateFingerprint: hex.EncodeToString(sum[:])})
	a := AgentAuth{Store: st}

	req := func(pass string, withCert bool) *http.Request {
		r := httptest.NewRequest("GET", "/usp", nil)
		if pass != "" {
			r.SetBasicAuth("", pass)
		}
		if withCert {
			r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
		}
		return r
	}
	cases := []struct {
		eid      string
		pass     string
		withCert bool
		ok       bool
	}{
		{"os::A-1", "pw", false, true},
		{"os::A-1", "bad", false, false},
		{"os::A-2", "", true, true},
		{"os::A-2", "", false, false},
		{"os::A-3", "pw", true, true},
		{"os::A-3", "pw", false, false},
		{"os::A-3", "", true, false},
		{"os::unknown", "pw", true, false},
	}
	for _, tc := range cases {
		_, err := a.AuthenticateAgent(req(tc.pass, tc.withCert), tc.eid)
		if (err == nil) != tc.ok {
			t.Errorf("%s pass=%q cert=%v: err = %v", tc.eid, tc.pass, tc.withCert, err)
		}
		if err != nil && !errors.Is(err, usp.ErrAgentRefused) {
			t.Errorf("%s: a refusal must wrap ErrAgentRefused: %v", tc.eid, err)
		}
	}
}
