package httpapi

import (
	"sync"
	"time"
)

type limiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	now     func() time.Time
	buckets map[string]bucket
}

type bucket struct {
	tokens float64
	seen   time.Time
}

func newLimiter(rate, burst float64, now func() time.Time) *limiter {
	return &limiter{
		rate: rate, burst: burst, now: now,
		buckets: make(map[string]bucket),
	}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		b = bucket{tokens: l.burst, seen: now}
	}
	elapsed := now.Sub(b.seen).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	b.tokens = min(l.burst, b.tokens+elapsed*l.rate)
	b.seen = now

	allowed := b.tokens >= 1
	if allowed {
		b.tokens--
	}
	l.buckets[key] = b
	return allowed
}
