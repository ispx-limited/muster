package auth

import (
	"net"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

type limiterEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// RateLimiter throttles authentication failures, never attempts, and
// admissions on trust.
//
// Two failure budgets, both refilled per minute: one per device (source
// address plus OUI and serial), which is what slows a password guess
// against one CPE, and one per source address, which is what slows a
// guess sprayed across many identities from one place. A check spends
// nothing; only a recorded failure does. Counting attempts instead
// refuses whole fleets: a carrier NAT puts thousands of CPEs behind one
// address, and their successful Informs would exhaust it.
//
// The address budget is addressBudgetMultiplier times the device budget
// for the same reason: an address is shared, so the handful of devices
// behind it that fail (a stale credential after a factory reset, a
// firmware that answers the challenge wrongly) must not refuse the rest.
//
// The trust budget, per source address, is the one spent on success. It
// is for a host that admits some devices without verifying a credential
// (on first contact from a known network, say): one address must not
// admit devices that way without limit.
type RateLimiter struct {
	deviceLimit  rate.Limit
	deviceBurst  int
	addressLimit rate.Limit
	addressBurst int
	trustLimit   rate.Limit
	trustBurst   int
	evictTTL     time.Duration

	mu       sync.Mutex
	limiters map[string]*limiterEntry
	done     chan struct{}

	trustedCIDRs []*net.IPNet
}

// addressBudgetMultiplier is how many devices' worth of failures one
// source address may accumulate per minute before it is refused.
const addressBudgetMultiplier = 100

// NewRateLimiter creates a rate limiter allowing perMinute failures per
// device, addressBudgetMultiplier times that per source address, and
// trustPerMinute admissions on trust per source address; zero admits no
// device on trust. trustedProxies is a list of CIDR strings for trusted
// proxy networks.
func NewRateLimiter(perMinute, trustPerMinute int, trustedProxies []string) *RateLimiter {
	var cidrs []*net.IPNet
	for _, cidr := range trustedProxies {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			continue
		}
		cidrs = append(cidrs, ipNet)
	}

	addressPerMinute := perMinute * addressBudgetMultiplier
	rl := &RateLimiter{
		deviceLimit:  rate.Limit(float64(perMinute) / 60.0),
		deviceBurst:  perMinute,
		addressLimit: rate.Limit(float64(addressPerMinute) / 60.0),
		addressBurst: addressPerMinute,
		trustLimit:   rate.Limit(float64(max(trustPerMinute, 0)) / 60.0),
		trustBurst:   max(trustPerMinute, 0),
		evictTTL:     5 * time.Minute,
		limiters:     make(map[string]*limiterEntry),
		done:         make(chan struct{}),
		trustedCIDRs: cidrs,
	}
	go rl.evictor()
	return rl
}

// AllowIP reports whether the source address still has failure budget.
// It spends nothing: a successful authentication costs the address no
// budget at all.
func (rl *RateLimiter) AllowIP(remoteAddr, xForwardedFor string) bool {
	ip := rl.extractIP(remoteAddr, xForwardedFor)
	return rl.hasBudget(addressKey(ip), rl.addressLimit, rl.addressBurst)
}

// AllowDevice reports whether the device (source address, OUI and
// serial) still has failure budget. It spends nothing.
func (rl *RateLimiter) AllowDevice(remoteAddr, xForwardedFor, oui, serial string) bool {
	ip := rl.extractIP(remoteAddr, xForwardedFor)
	return rl.hasBudget(deviceKey(ip, oui, serial), rl.deviceLimit, rl.deviceBurst)
}

// RecordFailure spends one unit of budget from the source address and
// one from the device. Called for a presented credential that did not
// authenticate; a missing credential is the challenge flow, not a
// failure, and is never recorded.
func (rl *RateLimiter) RecordFailure(remoteAddr, xForwardedFor, oui, serial string) {
	ip := rl.extractIP(remoteAddr, xForwardedFor)
	rl.spend(addressKey(ip), rl.addressLimit, rl.addressBurst)
	rl.spend(deviceKey(ip, oui, serial), rl.deviceLimit, rl.deviceBurst)
}

// TakeTrustAdmission spends one of the source address's admissions on
// trust, reporting false, and spending nothing, when none is left.
func (rl *RateLimiter) TakeTrustAdmission(remoteAddr, xForwardedFor string) bool {
	ip := rl.extractIP(remoteAddr, xForwardedFor)
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return rl.entry(trustKey(ip), rl.trustLimit, rl.trustBurst).limiter.Allow()
}

// ClientIP extracts the client IP from the request, respecting trusted proxies.
func (rl *RateLimiter) ClientIP(remoteAddr, xForwardedFor string) string {
	return rl.extractIP(remoteAddr, xForwardedFor)
}

// Stop halts the background evictor.
func (rl *RateLimiter) Stop() {
	close(rl.done)
}

func addressKey(ip string) string { return ip }

func deviceKey(ip, oui, serial string) string { return ip + ":" + oui + ":" + serial }

func trustKey(ip string) string { return "trust:" + ip }

func (rl *RateLimiter) entry(key string, limit rate.Limit, burst int) *limiterEntry {
	entry, ok := rl.limiters[key]
	if !ok {
		entry = &limiterEntry{limiter: rate.NewLimiter(limit, burst)}
		rl.limiters[key] = entry
	}
	entry.lastSeen = time.Now()
	return entry
}

func (rl *RateLimiter) hasBudget(key string, limit rate.Limit, burst int) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return rl.entry(key, limit, burst).limiter.Tokens() >= 1
}

func (rl *RateLimiter) spend(key string, limit rate.Limit, burst int) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.entry(key, limit, burst).limiter.Allow()
}

func (rl *RateLimiter) extractIP(remoteAddr, xForwardedFor string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}

	if xForwardedFor == "" || len(rl.trustedCIDRs) == 0 {
		return host
	}

	// Use rightmost untrusted IP from X-Forwarded-For.
	remoteIP := net.ParseIP(host)
	if remoteIP == nil || !rl.isTrusted(remoteIP) {
		return host
	}

	// Walk from right to left, find the first non-trusted IP.
	parts := splitXFF(xForwardedFor)
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(parts[i])
		if ip == nil {
			continue
		}
		if !rl.isTrusted(ip) {
			return ip.String()
		}
	}
	return host
}

func (rl *RateLimiter) isTrusted(ip net.IP) bool {
	for _, cidr := range rl.trustedCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

func splitXFF(xff string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(xff); i++ {
		if xff[i] == ',' {
			part := trimSpace(xff[start:i])
			if part != "" {
				parts = append(parts, part)
			}
			start = i + 1
		}
	}
	if part := trimSpace(xff[start:]); part != "" {
		parts = append(parts, part)
	}
	return parts
}

func trimSpace(s string) string {
	for len(s) > 0 && s[0] == ' ' {
		s = s[1:]
	}
	for len(s) > 0 && s[len(s)-1] == ' ' {
		s = s[:len(s)-1]
	}
	return s
}

func (rl *RateLimiter) evictor() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-rl.done:
			return
		case <-ticker.C:
			rl.mu.Lock()
			now := time.Now()
			for k, e := range rl.limiters {
				if now.Sub(e.lastSeen) > rl.evictTTL {
					delete(rl.limiters, k)
				}
			}
			rl.mu.Unlock()
		}
	}
}
