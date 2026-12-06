package share

import (
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

func block(n int, seq uint64) *driver.Block {
	return &driver.Block{Format: driver.FormatCU8, Samples: make([]byte, n), Seq: seq, Center: 131_000_000, Rate: 2_400_000}
}

func TestPublishCopiesToEverySubscriberOfTheDevice(t *testing.T) {
	h := NewHub()
	if h.Active() {
		t.Fatal("an empty hub must be inactive")
	}
	a, b, other := h.Subscribe("d0", 4), h.Subscribe("d0", 4), h.Subscribe("d1", 4)
	src := block(8, 7)
	src.Samples[3] = 99
	h.Publish("d0", src)
	for _, s := range []*Sub{a, b} {
		got := <-s.Blocks()
		if got.Seq != 7 || got.Samples[3] != 99 || got.Rate != 2_400_000 {
			t.Fatalf("copy: %+v", got)
		}
		got.Samples[3] = 0 // a copy: the source and the other copy are untouched
		got.Release()
	}
	if src.Samples[3] != 99 {
		t.Fatal("the subscriber's copy aliases the provider's block")
	}
	select {
	case <-other.Blocks():
		t.Fatal("a block of another device was delivered")
	default:
	}
	a.Close()
	b.Close()
	other.Close()
	if h.Active() {
		t.Fatal("closing every subscription must make the hub inactive")
	}
}

func TestSlowSubscriberLosesBlocksNotTheProvider(t *testing.T) {
	h := NewHub()
	s := h.Subscribe("d0", 2)
	for i := 0; i < 5; i++ {
		h.Publish("d0", block(4, uint64(i)))
	}
	if s.Dropped() != 3 {
		t.Fatalf("dropped %d, want 3", s.Dropped())
	}
	s.Close()
	s.Close() // idempotent
	h.Publish("d0", block(4, 9))
}

func TestFits(t *testing.T) {
	c := int64(131_000_000)
	if !Fits([]int64{c - 1_000_000, c + 1_000_000}, c, 2_400_000) {
		t.Error("±1 MHz fits in 2.4 MS/s (±1.032 MHz usable)")
	}
	if Fits([]int64{c + 1_100_000}, c, 2_400_000) {
		t.Error("+1.1 MHz is on the rolled-off edge")
	}
	if Fits(nil, c, 2_400_000) {
		t.Error("nothing requested is not a fit")
	}
}

func TestModeNames(t *testing.T) {
	if Simultaneous.String() != "simultaneous" || TimeShared.String() != "time-shared" || Refused.String() != "refused" {
		t.Fatal("names")
	}
}

func TestReceivedCountsTheSignalDelivered(t *testing.T) {
	h := NewHub()
	s := h.Subscribe("d0", 4)
	h.Publish("d0", &driver.Block{Format: driver.FormatCU8, Samples: make([]byte, 2*24_000), Rate: 2_400_000}) // 10 ms
	h.Publish("d0", &driver.Block{Format: driver.FormatCU8, Samples: make([]byte, 2*24_000), Rate: 2_400_000})
	if got := s.Received(); got != 20*time.Millisecond {
		t.Fatalf("received %v, want 20ms", got)
	}
	if f := s.Fraction(); f < 0 || f > 1 {
		t.Fatalf("fraction %v", f)
	}
	s.Close()
}
