package ws

import (
	"fmt"
	"sync"
	"time"
)

// wsLimiter provides per-user token buckets for WebSocket actions and
// per-(user, message) report deduplication (HYT-08b).
type wsLimiter struct {
	mu       sync.Mutex
	buckets  map[string]*wsBucket
	reported map[string]time.Time
}

type wsBucket struct {
	tokens float64
	last   time.Time
}

func newWSLimiter() *wsLimiter {
	return &wsLimiter{
		buckets:  map[string]*wsBucket{},
		reported: map[string]time.Time{},
	}
}

func (l *wsLimiter) allow(userID int64, scope string, ratePerMin, burst float64) bool {
	if l == nil {
		return true
	}
	now := time.Now()
	key := fmt.Sprintf("%s:%d", scope, userID)
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 4096 {
		cutoff := now.Add(-30 * time.Minute)
		for k, b := range l.buckets {
			if b.last.Before(cutoff) {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &wsBucket{tokens: burst, last: now}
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

// markReported returns false if userID already reported msgID within the last hour.
func (l *wsLimiter) markReported(userID int64, msgID int) bool {
	if l == nil {
		return true
	}
	now := time.Now()
	key := fmt.Sprintf("%d:%d", userID, msgID)
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.reported) > 4096 {
		cutoff := now.Add(-time.Hour)
		for k, t := range l.reported {
			if t.Before(cutoff) {
				delete(l.reported, k)
			}
		}
	}
	if t, ok := l.reported[key]; ok && now.Sub(t) < time.Hour {
		return false
	}
	l.reported[key] = now
	return true
}
