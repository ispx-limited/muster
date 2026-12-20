// Package egress decides where outbound HTTP made on behalf of a device
// or of configuration may go.
//
// A connection request goes to the ConnectionRequestURL the CPE
// reported, and a webhook to the URL in the config. Each is a
// server-side request forgery path: a CPE, or whoever writes the config,
// naming the cloud metadata endpoint or a service on the same host, and
// muster connecting to it with a credential attached.
//
// The policy refuses, at dial time, the address classes nothing an
// operator talks to lives on (loopback, link-local including
// 169.254.169.254, unspecified, multicast, broadcast) and any host the
// process is told to protect. Private ranges stay open: an ISP's OSS and
// its CPEs live on them. The check runs on the resolved addresses and the
// connection goes to the address that was checked, so a name that
// resolves differently a moment later gains nothing. Redirects are not
// followed, so a permitted host cannot hand the request on to a refused
// one with the credential still attached.
//
// Allowed prefixes are the escape hatch, for a lab that keeps a CPE or a
// receiver on a loopback or link-local address.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrDenied is wrapped by every refusal.
var ErrDenied = errors.New("egress: destination refused")

// Policy is one set of refusals. Default is the process's policy;
// Permissive refuses nothing and exists for tests that stand up a
// receiver on loopback.
type Policy struct {
	mu         sync.RWMutex
	allow      []netip.Prefix
	protected  map[string]struct{}
	permissive bool
}

// New returns a policy that also allows the given prefixes despite the
// class rules. A prefix that does not parse is an error.
func New(allow ...string) (*Policy, error) {
	p := &Policy{protected: map[string]struct{}{}}
	for _, raw := range allow {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		pre, err := netip.ParsePrefix(raw)
		if err != nil {
			return nil, fmt.Errorf("egress: %q is not a prefix: %w", raw, err)
		}
		p.allow = append(p.allow, pre.Masked())
	}
	return p, nil
}

// Default refuses the address classes and allows nothing extra.
func Default() *Policy {
	p, _ := New()
	return p
}

// Permissive returns a policy that refuses nothing.
func Permissive() *Policy {
	return &Policy{permissive: true, protected: map[string]struct{}{}}
}

// Protect registers the hosts behind the given URLs or host:port
// strings as refused destinations: the services the process itself
// depends on, which nothing a device names has business reaching.
// Unparseable or empty values are ignored.
func (p *Policy) Protect(targets ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, t := range targets {
		for _, host := range hostsOf(t) {
			p.protected[strings.ToLower(host)] = struct{}{}
		}
	}
}

// hostsOf extracts the host names or addresses a target names. A URL
// gives its host; a bare host:port or host gives itself; a Postgres or
// NATS URL with several hosts gives each.
func hostsOf(target string) []string {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}
	var hosts []string
	if strings.Contains(target, "://") {
		u, err := url.Parse(target)
		if err != nil {
			return nil
		}
		// url.Host may be "a:1,b:2" for a multi-host DSN.
		for _, h := range strings.Split(u.Host, ",") {
			if host := hostOnly(h); host != "" {
				hosts = append(hosts, host)
			}
		}
		return hosts
	}
	for _, h := range strings.Split(target, ",") {
		if host := hostOnly(h); host != "" {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func hostOnly(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	return strings.Trim(hostport, "[]")
}

// Check reports whether a connection to host, which resolved to addrs,
// is permitted. host is compared against the protected names; every
// address is tested against the class rules, so one refused address
// among several refuses the host.
func (p *Policy) Check(host string, addrs []netip.Addr) error {
	if p.permissive {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if _, protected := p.protected[strings.ToLower(host)]; protected {
		return fmt.Errorf("%w: %s is a service this deployment depends on", ErrDenied, host)
	}
	for _, a := range addrs {
		a = a.Unmap()
		if p.allowed(a) {
			continue
		}
		if reason := refusedClass(a); reason != "" {
			return fmt.Errorf("%w: %s resolves to %s, a %s address", ErrDenied, host, a, reason)
		}
	}
	return nil
}

func (p *Policy) allowed(a netip.Addr) bool {
	for _, pre := range p.allow {
		if pre.Contains(a) {
			return true
		}
	}
	return false
}

var broadcastV4 = netip.MustParseAddr("255.255.255.255")

func refusedClass(a netip.Addr) string {
	switch {
	case !a.IsValid():
		return "invalid"
	case a.IsUnspecified():
		return "unspecified"
	case a.IsLoopback():
		return "loopback"
	case a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		return "link-local"
	case a.IsMulticast(), a.IsInterfaceLocalMulticast():
		return "multicast"
	case a == broadcastV4:
		return "broadcast"
	}
	return ""
}

// Client returns an http.Client whose every connection passes the
// policy and which does not follow redirects. A zero timeout leaves the
// per-request deadline to the caller's context.
func (p *Policy) Client(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: p.Transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Transport returns an http.Transport that dials through the policy.
// No proxy from the environment: a proxy would carry the request past
// the check.
func (p *Policy) Transport() *http.Transport {
	return &http.Transport{
		Proxy:               nil,
		DialContext:         p.DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
	}
}

// DialContext resolves addr, checks every address, and connects to the
// first permitted one in resolver order.
func (p *Policy) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var addrs []netip.Addr
	if ip, perr := netip.ParseAddr(strings.Trim(host, "[]")); perr == nil {
		addrs = []netip.Addr{ip}
	} else {
		resolved, rerr := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if rerr != nil {
			return nil, rerr
		}
		addrs = resolved
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("egress: %s resolves to no address", host)
	}
	if err := p.Check(host, addrs); err != nil {
		return nil, err
	}
	var d net.Dialer
	var last error
	for _, a := range addrs {
		conn, derr := d.DialContext(ctx, network, net.JoinHostPort(a.Unmap().String(), port))
		if derr == nil {
			return conn, nil
		}
		last = derr
	}
	return nil, last
}
