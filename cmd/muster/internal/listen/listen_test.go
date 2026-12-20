package listen

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	proxyproto "github.com/pires/go-proxyproto"

	"github.com/ispx-limited/muster/cmd/muster/internal/config"
)

var logger = slog.New(slog.DiscardHandler)

// echo answers with the client address and any X-Forwarded-For the
// handler sees.
var echo = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	io.WriteString(w, host+"|"+r.Header.Get("X-Forwarded-For"))
})

func start(t *testing.T, l config.Listener) string {
	t.Helper()
	l.Address = "127.0.0.1:0"
	s, err := Open(l, echo, Options{}, logger)
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	t.Cleanup(func() { s.HTTP.Close() })
	return s.Listener.Addr().String()
}

func get(t *testing.T, client *http.Client, url, xff string) string {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestForwardedForIsBelievedOnlyFromTrustedProxies(t *testing.T) {
	trusting := start(t, config.Listener{TrustedProxies: []string{"127.0.0.0/8"}})
	if got := get(t, http.DefaultClient, "http://"+trusting, "203.0.113.9"); got != "203.0.113.9|" {
		t.Errorf("trusted: %q", got)
	}
	plain := start(t, config.Listener{})
	if got := get(t, http.DefaultClient, "http://"+plain, "203.0.113.9"); got != "127.0.0.1|" {
		t.Errorf("untrusted: %q; the header must be dropped", got)
	}
}

func TestProxyProtocol(t *testing.T) {
	addr := start(t, config.Listener{ProxyProtocol: true, TrustedProxies: []string{"127.0.0.0/8"}})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	h := proxyproto.HeaderProxyFromAddrs(1, &net.TCPAddr{IP: net.ParseIP("198.51.100.7"), Port: 4000}, conn.RemoteAddr())
	if _, err := h.WriteTo(conn); err != nil {
		t.Fatal(err)
	}
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\nX-Forwarded-For: 203.0.113.9\r\nConnection: close\r\n\r\n")
	b, _ := io.ReadAll(conn)
	if !strings.HasSuffix(string(b), "198.51.100.7|") {
		t.Errorf("response %q: want the PROXY address and no forwarded header", b)
	}
}

func TestProxyProtocolNeedsTheHeader(t *testing.T) {
	addr := start(t, config.Listener{ProxyProtocol: true, TrustedProxies: []string{"127.0.0.0/8"}})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	b, _ := io.ReadAll(conn)
	if strings.Contains(string(b), "200 OK") {
		t.Errorf("served a trusted proxy that sent no PROXY header: %q", b)
	}
}

func TestProxyProtocolFromAnUntrustedPeerIsRefused(t *testing.T) {
	addr := start(t, config.Listener{ProxyProtocol: true, TrustedProxies: []string{"10.0.0.0/8"}})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	b, _ := io.ReadAll(conn)
	if strings.Contains(string(b), "200 OK") {
		t.Errorf("served a peer that is not a trusted proxy: %q", b)
	}
}

func writeCert(t *testing.T, dir, cn string) (certFile, keyFile string, cert *x509.Certificate) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	kder, _ := x509.MarshalECPrivateKey(key)
	certFile, keyFile = filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600)
	cert, _ = x509.ParseCertificate(der)
	return
}

func TestTLSVersionAndReload(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, first := writeCert(t, dir, "first")
	addr := start(t, config.Listener{TLS: &config.TLS{CertFile: certFile, KeyFile: keyFile}})

	dial := func(max uint16) (*tls.Conn, error) {
		return tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, MaxVersion: max})
	}
	if _, err := dial(tls.VersionTLS11); err == nil {
		t.Error("TLS 1.1 accepted by a listener with the default minimum")
	}
	c, err := dial(0)
	if err != nil {
		t.Fatal(err)
	}
	if !c.ConnectionState().PeerCertificates[0].Equal(first) {
		t.Error("wrong certificate")
	}
	c.Close()

	time.Sleep(10 * time.Millisecond)
	_, _, second := writeCert(t, dir, "second")
	// The reload is checked at most every ten seconds, so the check is
	// moved into the past rather than waited for.
	r := &reloader{certFile: certFile, keyFile: keyFile, logger: logger}
	r.load()
	r.checked = time.Now().Add(-time.Minute)
	r.modTime = time.Time{}
	got, _ := r.get(nil)
	leaf, _ := x509.ParseCertificate(got.Certificate[0])
	if !leaf.Equal(second) {
		t.Error("renewed certificate not picked up")
	}
}

func TestLegacyTLSListener(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, _ := writeCert(t, dir, "legacy")
	addr := start(t, config.Listener{TLS: &config.TLS{CertFile: certFile, KeyFile: keyFile, MinVersion: "1.0"}})
	c, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10})
	if err != nil {
		t.Fatalf("TLS 1.0 refused by a 1.0 listener: %v", err)
	}
	c.Close()
}
