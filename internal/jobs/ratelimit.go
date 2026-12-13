package jobs

import (
	"context"
	"sync"
	"time"
)

// Bucket is a token bucket: Rate tokens per minute, holding at most Burst.
// Callers take tokens with Wait; when the bucket is empty they wait for it to
// refill. It is safe for concurrent use.
type Bucket struct {
	mu     sync.Mutex
	rate   float64 // tokens per second
	burst  float64
	tokens float64
	last   time.Time
	now    func() time.Time
}

// NewBucket starts full. burst < 1 means 1.
func NewBucket(perMinute, burst int) *Bucket {
	b := &Bucket{now: time.Now}
	b.set(perMinute, burst)
	b.tokens = b.burst
	b.last = b.now()
	return b
}

func (b *Bucket) set(perMinute, burst int) {
	if perMinute < 1 {
		perMinute = 1
	}
	if burst < 1 {
		burst = 1
	}
	b.rate = float64(perMinute) / 60
	b.burst = float64(burst)
}

// SetRate changes the rate and burst, keeping the tokens already earned.
func (b *Bucket) SetRate(perMinute, burst int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refill()
	b.set(perMinute, burst)
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
}

func (b *Bucket) refill() {
	t := b.now()
	if el := t.Sub(b.last).Seconds(); el > 0 {
		b.tokens += el * b.rate
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
	}
	b.last = t
}

// Reserve takes n tokens now (the balance may go negative) and returns how
// long the caller must wait before acting.
func (b *Bucket) Reserve(n int) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refill()
	b.tokens -= float64(n)
	if b.tokens >= 0 {
		return 0
	}
	return time.Duration(-b.tokens / b.rate * float64(time.Second))
}

// Wait blocks until n tokens are available or ctx ends.
func (b *Bucket) Wait(ctx context.Context, n int) error {
	d := b.Reserve(n)
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		b.mu.Lock()
		b.tokens += float64(n) // give the reservation back
		b.mu.Unlock()
		return ctx.Err()
	}
}

// burstFor allows a short burst of about 10 seconds' worth of calls.
func burstFor(perMinute int) int {
	if b := perMinute / 6; b > 1 {
		return b
	}
	return 1
}
