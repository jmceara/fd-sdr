package backoff

import (
	"context"
	"testing"
	"time"
)

func TestBackoff_DoublesToMaxAndResets(t *testing.T) {
	b := New(Policy{Initial: time.Second, Max: 5 * time.Second, Jitter: -1}, 7)
	var got []time.Duration
	for i := 0; i < 5; i++ {
		got = append(got, b.Next())
	}
	want := []time.Duration{1, 2, 4, 5, 5}
	for i := range want {
		if got[i] != want[i]*time.Second {
			t.Fatalf("wait %d = %v, want %vs (all %v)", i, got[i], want[i], got)
		}
	}
	if b.Attempts() != 5 {
		t.Fatalf("attempts %d", b.Attempts())
	}
	b.Reset()
	if d := b.Next(); d != time.Second {
		t.Fatalf("after reset %v", d)
	}
}

func TestBackoff_JitterStaysInsideTwentyPercent(t *testing.T) {
	b := New(Policy{}, 42)
	lo, hi := time.Duration(0.8*float64(time.Second)), time.Duration(1.2*float64(time.Second))
	for i := 0; i < 50; i++ {
		b.Reset()
		if d := b.Next(); d < lo || d > hi {
			t.Fatalf("jittered first wait %v outside ±20%%", d)
		}
	}
	for i := 0; i < 20; i++ {
		b.Next()
	}
	if d := b.Next(); d > time.Duration(1.2*float64(DefaultMax)) {
		t.Fatalf("wait %v above the 30 s cap + jitter", d)
	}
}

func TestPolicy_Bounded(t *testing.T) {
	p := Policy{Initial: time.Millisecond, Max: time.Microsecond, Jitter: 3}.Bounded()
	if p.Initial != MinInterval || p.Max != MinInterval || p.Jitter != 0.5 {
		t.Fatalf("%+v", p)
	}
	d := Policy{}.Bounded()
	if d.Initial != DefaultInitial || d.Max != DefaultMax || d.Jitter != 0.2 {
		t.Fatalf("defaults %+v", d)
	}
}

func TestReal_SleepHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (Real{}).Sleep(ctx, time.Hour); err == nil {
		t.Fatal("cancelled sleep returned nil")
	}
}
