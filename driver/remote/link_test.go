package remote

import (
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// feed gives l blocks of n samples every step for d, each reported with lost blocks before it.
func feed(l *Link, t0 time.Time, d, step time.Duration, n int, lost uint64) time.Time {
	t := t0
	for el := time.Duration(0); el <= d; el += step {
		l.Observe(t, n, lost, 2_048_000, driver.FormatCU8)
		t = t.Add(step)
	}
	return t
}

func TestLink_HealthySlowAndBack(t *testing.T) {
	l := NewLink(time.Second)
	t0 := time.Unix(1000, 0)
	// 2048 samples every ms = the full 2.048 MS/s.
	t1 := feed(l, t0, 2*time.Second, time.Millisecond, 2048, 0)
	s := l.State()
	if !s.Ready || s.Slow || s.Share < 0.99 || s.GotMbps < 32 {
		t.Fatalf("healthy: %+v", s)
	}
	// 80 % arrives: slow.
	t2 := feed(l, t1, 2*time.Second, time.Millisecond, 1638, 0)
	if s = l.State(); !s.Slow || s.Share > 0.85 {
		t.Fatalf("slow: %+v", s)
	}
	// 93 %: between the thresholds, stays slow (no flapping).
	t3 := feed(l, t2, 2*time.Second, time.Millisecond, 1905, 0)
	if s = l.State(); !s.Slow {
		t.Fatalf("hysteresis: %+v", s)
	}
	// Full rate again: healthy.
	t4 := feed(l, t3, 2*time.Second, time.Millisecond, 2048, 0)
	if s = l.State(); s.Slow {
		t.Fatalf("recovered: %+v", s)
	}
	// Full rate but blocks lost on the way: slow.
	feed(l, t4, 2*time.Second, time.Millisecond, 2048, 1)
	if s = l.State(); !s.Slow {
		t.Fatalf("lost blocks: %+v", s)
	}
}

func TestLink_NotReadyAndRateChange(t *testing.T) {
	l := NewLink(0)
	if l.window != DefaultLinkWindow || l.State().Ready {
		t.Fatal("defaults")
	}
	t0 := time.Unix(0, 0)
	l.Observe(t0, 2048, 0, 2_048_000, driver.FormatCU8)
	l.Observe(t0.Add(5*time.Second), 2048, 0, 2_048_000, driver.FormatCU8)
	// a new rate restarts the window: nothing is judged at the old one
	l.Observe(t0.Add(11*time.Second), 2048, 0, 1_024_000, driver.FormatCU8)
	if l.State().Ready {
		t.Fatal("judged across a rate change")
	}
	l.Observe(t0, 2048, 0, 0, driver.FormatCU8) // no rate: ignored
}
