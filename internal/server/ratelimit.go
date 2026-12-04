package server

import (
	"context"
	"net"
	"net/http"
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

func (l *authLimiter) clientIP(r *http.Request) string {
	if l != nil && l.trustProxy {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			if ip := net.ParseIP(cf); ip != nil {
				return ip.String()
			}
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if ip := net.ParseIP(strings.TrimSpace(first)); ip != nil {
				return ip.String()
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
	if st.count >= 5 {
		shift := st.count - 5
		if shift > 8 {
			shift = 8
		}
		delay := time.Duration(1<<shift) * time.Second
		if delay > 5*time.Minute {
			delay = 5 * time.Minute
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
