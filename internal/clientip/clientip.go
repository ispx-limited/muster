// Package clientip finds the address a request came from when proxies
// may sit in front of the server.
//
// X-Forwarded-For is believed only when the connection itself comes
// from a trusted proxy, and then only as far as the proxies it lists are
// trusted: the address taken is the rightmost one no trusted proxy
// added. Anything else in the header was written by the client.
package clientip

import (
	"net"
	"strings"
)

// Resolver holds the trusted proxy networks.
type Resolver struct {
	trusted []*net.IPNet
}

// New returns a Resolver trusting the given CIDRs. An entry that does
// not parse is skipped.
func New(cidrs []string) *Resolver {
	r := &Resolver{}
	for _, c := range cidrs {
		if _, n, err := net.ParseCIDR(c); err == nil {
			r.trusted = append(r.trusted, n)
		}
	}
	return r
}

// ClientIP returns the client address for a connection from remoteAddr
// (host:port, or a bare host) carrying the given X-Forwarded-For value.
func (r *Resolver) ClientIP(remoteAddr, xForwardedFor string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if xForwardedFor == "" || r == nil || len(r.trusted) == 0 {
		return host
	}
	remote := net.ParseIP(host)
	if remote == nil || !r.isTrusted(remote) {
		return host
	}
	parts := strings.Split(xForwardedFor, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip == nil {
			continue
		}
		if !r.isTrusted(ip) {
			return ip.String()
		}
	}
	return host
}

func (r *Resolver) isTrusted(ip net.IP) bool {
	for _, n := range r.trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
