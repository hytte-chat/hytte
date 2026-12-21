package server

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"time"
)

// authLimiter provides per-IP token-bucket limiting, per-key exponential
// failure backoff, and a global bcrypt concurrency semaphore (HYT-04, HYT-09).
type authLimiter struct {
	mu         sync.Mutex
	buckets    map[string]*tokenBucket
	fails      map[string]*failState
	bcryptSem  chan struct{}
	trustProxy bool
	// proxies are the peers (besides loopback) whose forwarding headers
	// are believed when trustProxy is set (L-3).
	proxies []netip.Prefix
}

// DefaultTrustedProxies is what --trust-proxy believes without
// --trusted-proxies: loopback (always) plus private networks, where a
// reverse proxy in front of hytte normally sits.
var DefaultTrustedProxies = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type failState struct {
	count   int
	until   time.Time
	updated time.Time
}

func newAuthLimiter(trustProxy bool) *authLimiter {
	n := runtime.GOMAXPROCS(0)
	if n < 4 {
		n = 4
	}
	return &authLimiter{
		buckets:    map[string]*tokenBucket{},
		fails:      map[string]*failState{},
		bcryptSem:  make(chan struct{}, n),
		trustProxy: trustProxy,
	}
}

func (l *authLimiter) isProxy(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() {
		return true
	}
	for _, p := range l.proxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// trustedPeer reports whether r came straight from a trusted proxy, so its
// forwarding headers (client IP, scheme) may be believed (L-3). Anyone else
// could simply send those headers themselves.
func (l *authLimiter) trustedPeer(r *http.Request) bool {
	if l == nil || !l.trustProxy {
		return false
	}
	ip, err := netip.ParseAddr(hostOnly(r.RemoteAddr))
	return err == nil && l.isProxy(ip)
}

func (l *authLimiter) clientIP(r *http.Request) string {
	if l.trustedPeer(r) {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			if ip := net.ParseIP(cf); ip != nil {
				return ip.String()
			}
		}
		// Right to left: each proxy appends the address it received from,
		// so the first one that isn't a trusted proxy is the client. The
		// left-most entries are whatever the client claimed.
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(strings.Join(xff, ","), ",")
			for i := len(parts) - 1; i >= 0; i-- {
				ip, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
				if err != nil {
					break
				}
				if !l.isProxy(ip) || i == 0 {
					return ip.Unmap().String()
				}
			}
		}
	}
	return hostOnly(r.RemoteAddr)
}

// allow checks a token bucket (ratePerMin tokens per minute, burst capacity).
func (l *authLimiter) allow(key string, ratePerMin, burst float64) bool {
	if l == nil {
		return true
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 4096 {
		cutoff := now.Add(-15 * time.Minute)
		for k, b := range l.buckets {
			if b.last.Before(cutoff) {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &tokenBucket{tokens: burst, last: now}
		l.buckets[key] = b
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * (ratePerMin / 60.0)
		if b.tokens > burst {
			b.tokens = burst
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// checkBackoff reports whether key is currently in exponential failure backoff.
func (l *authLimiter) checkBackoff(key string) (retryAfter time.Duration, ok bool) {
	if l == nil {
		return 0, true
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	st, exists := l.fails[key]
	if !exists {
		return 0, true
	}
	if now.Sub(st.updated) > 15*time.Minute {
		delete(l.fails, key)
		return 0, true
	}
	if now.Before(st.until) {
		return time.Until(st.until), false
	}
	return 0, true
}

// recordFail increments the failure count for key and applies exponential
// backoff starting after 5 consecutive failures (2s, 4s, ..., capped at 5m).
func (l *authLimiter) recordFail(key string) {
	l.recordFailAfter(key, 5, 5*time.Minute)
}

// recordFailAfter is recordFail with backoff starting after threshold
// failures and capped at maxDelay.
func (l *authLimiter) recordFailAfter(key string, threshold int, maxDelay time.Duration) {
	if l == nil {
		return
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.fails) > 4096 {
		cutoff := now.Add(-15 * time.Minute)
		for k, st := range l.fails {
			if st.updated.Before(cutoff) {
				delete(l.fails, k)
			}
		}
	}
	st, ok := l.fails[key]
	if !ok || now.Sub(st.updated) > 15*time.Minute {
		st = &failState{}
		l.fails[key] = st
	}
	st.count++
	st.updated = now
	if st.count >= threshold {
		shift := st.count - threshold
		if shift > 8 {
			shift = 8
		}
		delay := time.Duration(1<<shift) * time.Second
		if delay > maxDelay {
			delay = maxDelay
		}
		st.until = now.Add(delay)
	}
}

func (l *authLimiter) resetFail(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.fails, key)
	l.mu.Unlock()
}

// acquireBcrypt bounds concurrent bcrypt work so unauthenticated floods
// cannot exhaust CPU (HYT-09). Returns a release func or false if busy.
func (l *authLimiter) acquireBcrypt(ctx context.Context) (func(), bool) {
	if l == nil {
		return func() {}, true
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case l.bcryptSem <- struct{}{}:
		return func() { <-l.bcryptSem }, true
	case <-ctx.Done():
		return nil, false
	case <-timer.C:
		return nil, false
	}
}
