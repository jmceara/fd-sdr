package device

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stepClock lets the test run one periodic pass at a time: Sleep reports on
// slept and waits for step (or the context).
type stepClock struct {
	mu    sync.Mutex
	now   time.Time
	slept chan struct{}
	step  chan struct{}
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *stepClock) Sleep(ctx context.Context, d time.Duration) error {
	c.slept <- struct{}{}
	select {
	case <-c.step:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// With a Probe, periodic passes list only when the token moves, a unit waits
// for another program, or FullEvery passed (a listing costs hundreds of ms of
// CPU on a small board when SoapySDR enumerates its modules).
func TestRun_ProbeSkipsUnchangedListings(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"))
	var lists atomic.Int32
	src.onList = func(int) { lists.Add(1) }
	var token atomic.Value
	token.Store("usb-1")
	clk := &stepClock{now: time.Unix(1000, 0), slept: make(chan struct{}), step: make(chan struct{})}
	m := New(Options{Sources: []Source{src}, clock: clk, Probe: func() string { return token.Load().(string) }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	pass := func() int32 { // one periodic pass; returns the listings so far
		clk.step <- struct{}{}
		<-clk.slept
		return lists.Load()
	}
	<-clk.slept
	if n := lists.Load(); n != 1 {
		t.Fatalf("first pass: %d listings", n)
	}
	if n := pass(); n != 1 {
		t.Fatalf("nothing changed: %d listings, want 1", n)
	}
	token.Store("usb-2")
	if n := pass(); n != 2 {
		t.Fatalf("token moved: %d listings, want 2", n)
	}
	if n := pass(); n != 2 {
		t.Fatalf("same token again: %d listings, want 2", n)
	}
	clk.advance(DefaultFullEvery)
	if n := pass(); n != 3 {
		t.Fatalf("FullEvery passed: %d listings, want 3", n)
	}
	m.mu.Lock()
	m.entries["fake:A"].State = Busy // refused by the driver: retried on each pass
	m.mu.Unlock()
	if n := pass(); n != 4 {
		t.Fatalf("busy unit: %d listings, want 4", n)
	}
	m.mu.Lock()
	m.entries["fake:A"].State, m.entries["fake:A"].External = Busy, true // a known program holds it
	m.mu.Unlock()
	if n := pass(); n != 4 {
		t.Fatalf("externally held unit: %d listings, want 4", n)
	}
	m.Rescan() // ends the current sleep; the woken pass lists
	<-clk.slept
	if n := lists.Load(); n != 5 {
		t.Fatalf("rescan: %d listings, want 5", n)
	}
}
