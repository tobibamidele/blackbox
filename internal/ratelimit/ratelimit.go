// Package ratelimit provides a small token bucket used both to respect the CoinGecko
// request budget (outbound) and to throttle API clients per IP (inbound).
package ratelimit

import (
	"context"
	"sync"
	"time"
)

// Bucket is a token bucket refilled continuously at a fixed rate.
type Bucket struct {
	mu     sync.Mutex
	tokens float64
	max    float64
	rate   float64 // tokens per second
	last   time.Time
}

// New builds a bucket that sustains perMinute operations and allows bursts of burst operations.
func New(perMinute, burst int) *Bucket {
	if burst < 1 {
		burst = 1
	}
	return &Bucket{tokens: float64(burst), max: float64(burst), rate: float64(perMinute) / 60, last: time.Now()}
}

// reserve takes one token if available, otherwise returns how long until one will be.
func (b *Bucket) reserve() (time.Duration, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if b.tokens > b.max {
		b.tokens = b.max
	}
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return 0, true
	}
	return time.Duration((1 - b.tokens) / b.rate * float64(time.Second)), false
}

// Allow takes a token without waiting and reports whether one was available.
func (b *Bucket) Allow() bool {
	_, ok := b.reserve()
	return ok
}

// Wait blocks until a token is available or ctx ends.
func (b *Bucket) Wait(ctx context.Context) error {
	for {
		d, ok := b.reserve()
		if ok {
			return nil
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}
