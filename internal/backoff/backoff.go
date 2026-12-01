// Ported from SatWebReceiver crates/swr-device/src/reconnect.rs (relicensed under Apache-2.0 by its author).

// Package backoff is the reconnection wait shared by the network sources and
// the device manager: 1 s doubling to 30 s with ±20 % jitter,
// and a Clock seam so tests never sleep.
package backoff

import (
	"context"
	"time"
)

// Defaults.
const (
	DefaultInitial = time.Second
	DefaultMax     = 30 * time.Second
	// MinInterval is the shortest interval a policy accepts.
	MinInterval = 100 * time.Millisecond
)

// Policy bounds the waits.
type Policy struct {
	Initial time.Duration // first wait (default 1 s)
	Max     time.Duration // longest wait (default 30 s)
	// Jitter is the ± fraction applied to every wait (default 0.2; negative = none).
	Jitter float64
}

// Bounded fills defaults and keeps Initial ≥ MinInterval and Max ≥ Initial.
func (p Policy) Bounded() Policy {
	if p.Initial == 0 {
		p.Initial = DefaultInitial
	}
	if p.Max == 0 {
		p.Max = DefaultMax
	}
	if p.Initial < MinInterval {
		p.Initial = MinInterval
	}
	if p.Max < p.Initial {
		p.Max = p.Initial
	}
	if p.Jitter == 0 {
		p.Jitter = 0.2
	}
	if p.Jitter < 0 {
		p.Jitter = 0
	}
	if p.Jitter > 0.5 {
		p.Jitter = 0.5
	}
	return p
}

// Backoff is the state of one reconnection. Not safe for concurrent use.
type Backoff struct {
	p        Policy
	interval time.Duration
	attempts int
	rng      uint64
}

// New starts a backoff; seed makes the jitter reproducible (0 = 1).
func New(p Policy, seed uint64) *Backoff {
	if seed == 0 {
		seed = 1
	}
	b := &Backoff{p: p.Bounded(), rng: seed}
	b.interval = b.p.Initial
	return b
}

// Next returns the wait before the next attempt and doubles the following one
// up to Max. The first call returns about Initial.
func (b *Backoff) Next() time.Duration {
	d := b.interval
	b.attempts++
	if b.interval < b.p.Max {
		b.interval *= 2
		if b.interval > b.p.Max {
			b.interval = b.p.Max
		}
	}
	if b.p.Jitter > 0 {
		// xorshift64*: uniform in [-1, 1).
		b.rng ^= b.rng >> 12
		b.rng ^= b.rng << 25
		b.rng ^= b.rng >> 27
		u := float64((b.rng*2685821657736338717)>>11)/float64(1<<52) - 1
		d = time.Duration(float64(d) * (1 + b.p.Jitter*u))
	}
	return d
}

// Attempts is how many waits Next has handed out since the last Reset.
func (b *Backoff) Attempts() int { return b.attempts }

// Reset restarts at the initial interval (after a successful connection).
func (b *Backoff) Reset() {
	b.interval = b.p.Initial
	b.attempts = 0
}

// Clock is the time seam: Now and a cancellable Sleep.
type Clock interface {
	Now() time.Time
	// Sleep waits d or until ctx ends (then it returns ctx.Err()).
	Sleep(ctx context.Context, d time.Duration) error
}

// Real is the wall clock.
type Real struct{}

// Now returns time.Now.
func (Real) Now() time.Time { return time.Now() }

// Sleep waits on a timer or the context.
func (Real) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
