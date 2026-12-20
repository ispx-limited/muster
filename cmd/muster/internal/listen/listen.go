// Package listen opens the binary's listeners: plain or TLS, behind a
// terminating proxy, or behind one passing TCP through with the PROXY
// protocol.
//
// Each listener settles the client's address itself, with its own
// trusted proxies, and hands the handler a request whose RemoteAddr is
// that address and which carries no X-Forwarded-For. A header from an
// address that is not a trusted proxy is dropped, so nothing downstream
// can be misled by one.
package listen

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	proxyproto "github.com/pires/go-proxyproto"

	"github.com/ispx-limited/muster/cmd/muster/internal/config"
	"github.com/ispx-limited/muster/internal/clientip"
)

// Options are the server timeouts for one kind of listener.
type Options struct {
	// WriteTimeout bounds writing a response. Zero is none, which a
	// stream or a held CWMP request needs.
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	// ReadTimeout bounds reading a whole request. Zero is none.
	ReadTimeout time.Duration
	// MaxHeaderBytes bounds a request's headers. Zero is Go's default.
	MaxHeaderBytes int
}

// Server is one open listener.
type Server struct {
	HTTP     *http.Server
	Listener net.Listener
}

// Open listens on l and returns the server, not yet serving.
func Open(l config.Listener, h http.Handler, opts Options, logger *slog.Logger) (*Server, error) {
	ln, err := net.Listen("tcp", l.Address)
	if err != nil {
		return nil, err
	}
	if l.ProxyProtocol {
		policy, err := proxyOnly(l.TrustedProxies)
		if err != nil {
			ln.Close()
			return nil, fmt.Errorf("%s: trusted_proxies: %w", l.Address, err)
		}
		ln = &proxyproto.Listener{Listener: ln, Policy: policy, ReadHeaderTimeout: 10 * time.Second}
	}
	if l.TLS != nil {
		tc, err := TLSConfig(l.TLS, logger)
		if err != nil {
			ln.Close()
			return nil, fmt.Errorf("%s: %w", l.Address, err)
		}
		ln = tls.NewListener(ln, tc)
	}

	// Behind the PROXY protocol the connection already has the client's
	// address, and any X-Forwarded-For is the client's own writing.
	var proxies *clientip.Resolver
	if !l.ProxyProtocol {
		proxies = clientip.New(l.TrustedProxies)
	}
	srv := &http.Server{
		Handler:           clientAddress(proxies, h),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       opts.ReadTimeout,
		WriteTimeout:      opts.WriteTimeout,
		IdleTimeout:       opts.IdleTimeout,
		MaxHeaderBytes:    opts.MaxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
	}
	return &Server{HTTP: srv, Listener: ln}, nil
}

// Serve serves until the server is shut down.
func (s *Server) Serve() error {
	err := s.HTTP.Serve(s.Listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// proxyOnly admits connections from the trusted proxies only, and
// requires each to open with a PROXY header. Anyone else is closed at
// once: this listener exists to be reached through the proxy.
func proxyOnly(cidrs []string) (proxyproto.PolicyFunc, error) {
	var nets []*net.IPNet
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return nil, err
		}
		nets = append(nets, n)
	}
	return func(upstream net.Addr) (proxyproto.Policy, error) {
		if tcp, ok := upstream.(*net.TCPAddr); ok {
			for _, n := range nets {
				if n.Contains(tcp.IP) {
					return proxyproto.REQUIRE, nil
				}
			}
		}
		return proxyproto.REJECT, proxyproto.ErrInvalidUpstream
	}, nil
}

func clientAddress(proxies *clientip.Resolver, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if proxies != nil {
			ip := proxies.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"))
			_, port, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				port = "0"
			}
			r.RemoteAddr = net.JoinHostPort(ip, port)
		}
		r.Header.Del("X-Forwarded-For")
		h.ServeHTTP(w, r)
	})
}

var versions = map[string]uint16{
	"1.0": tls.VersionTLS10, "1.1": tls.VersionTLS11, "1.2": tls.VersionTLS12, "1.3": tls.VersionTLS13,
}

// TLSConfig builds a listener's TLS. The certificate is read again when
// its files change, checked at most every ten seconds, so a renewal
// needs no restart.
func TLSConfig(c *config.TLS, logger *slog.Logger) (*tls.Config, error) {
	certs := &reloader{certFile: c.CertFile, keyFile: c.KeyFile, logger: logger}
	if err := certs.load(); err != nil {
		return nil, err
	}
	tc := &tls.Config{GetCertificate: certs.get, MinVersion: tls.VersionTLS12}
	if v, ok := versions[c.MinVersion]; ok {
		tc.MinVersion = v
	}
	if tc.MinVersion < tls.VersionTLS12 {
		// A CPE that only speaks TLS 1.0 or 1.1 usually only knows RSA key
		// exchange, which Go leaves out of its defaults. The listener that
		// allows the old versions allows the suites they need; the others
		// keep the defaults.
		for _, s := range tls.CipherSuites() {
			tc.CipherSuites = append(tc.CipherSuites, s.ID)
		}
	}
	switch c.ClientAuth {
	case "request":
		tc.ClientAuth = tls.VerifyClientCertIfGiven
	case "require":
		tc.ClientAuth = tls.RequireAndVerifyClientCert
	}
	if c.ClientCAFile != "" {
		pem, err := os.ReadFile(c.ClientCAFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("client_ca_file %s holds no certificate", c.ClientCAFile)
		}
		tc.ClientCAs = pool
	}
	return tc, nil
}

type reloader struct {
	certFile, keyFile string
	logger            *slog.Logger

	mu      sync.Mutex
	cert    *tls.Certificate
	modTime time.Time
	checked time.Time
}

func (r *reloader) load() error {
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return err
	}
	fi, err := os.Stat(r.certFile)
	if err != nil {
		return err
	}
	r.cert, r.modTime, r.checked = &cert, fi.ModTime(), time.Now()
	return nil
}

func (r *reloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.checked) > 10*time.Second {
		r.checked = time.Now()
		if fi, err := os.Stat(r.certFile); err == nil && !fi.ModTime().Equal(r.modTime) {
			if err := r.load(); err != nil {
				// Keep serving the certificate that works.
				r.logger.Error("listen: certificate reload failed", "file", r.certFile, "err", err)
			} else {
				r.logger.Info("listen: certificate reloaded", "file", r.certFile)
			}
		}
	}
	return r.cert, nil
}
