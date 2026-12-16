package remote

import (
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

func TestSmallestCoveringAndMbps(t *testing.T) {
	rates := []int{6_000_000, 3_000_000, 1_500_000, 750_000}
	for want, exp := range map[int]int{2_048_000: 3_000_000, 750_000: 750_000, 9_000_000: 6_000_000, 1: 750_000} {
		if got := SmallestCovering(rates, want); got != exp {
			t.Errorf("want %d: got %d", want, got)
		}
	}
	if SmallestCovering(nil, 5) != 0 {
		t.Error("empty list")
	}
	if m := Mbps(2_048_000, driver.FormatCU8); m < 32.7 || m > 32.8 {
		t.Errorf("cu8 %.2f", m)
	}
	if Mbps(2_048_000, driver.FormatCS16) != 2*Mbps(2_048_000, driver.FormatCU8) {
		t.Error("cs16 doubles cu8")
	}
	if SpanHz(3_000_000, driver.Capabilities{MaxSpanHz: 2_400_000}) != 2_400_000 || SpanHz(750_000, driver.Capabilities{MaxSpanHz: 2_400_000}) != 750_000 {
		t.Error("SpanHz")
	}
}
