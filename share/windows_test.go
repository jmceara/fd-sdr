package share

import "testing"

func TestGroup(t *testing.T) {
	// 1.7 MHz of narrow channels and a cluster 5 MHz above: two windows.
	f := []int64{136_975_000, 130_025_000, 131_725_000, 136_725_000, 131_125_000}
	w := Group(f, 880_000, 15_000)
	if len(w) != 2 || len(w[0].Freqs) != 3 || len(w[1].Freqs) != 2 {
		t.Fatalf("windows %+v", w)
	}
	for _, x := range w {
		for _, q := range x.Freqs {
			d := max(q-x.Center, x.Center-q)
			if d > 880_000 || d < 15_000 {
				t.Fatalf("%d Hz is %d Hz from the centre %d", q, d, x.Center)
			}
		}
	}
}

// A single channel, or one in the middle, must not sit on the centre, where the receiver's own offset is.
func TestGroup_KeepsTheCentreOffAChannel(t *testing.T) {
	for _, f := range [][]int64{{131_550_000}, {131_000_000, 131_200_000, 131_400_000}} {
		w := Group(f, 500_000, 15_000)
		for _, q := range w[0].Freqs {
			if max(q-w[0].Center, w[0].Center-q) < 15_000 {
				t.Fatalf("centre %d on the channel %d", w[0].Center, q)
			}
		}
	}
	// no room: the middle stays
	if w := Group([]int64{100_000, 200_000, 300_000}, 100_000, 15_000); w[0].Center != 200_000 {
		t.Fatalf("centre %d", w[0].Center)
	}
	if Group(nil, 1, 1) != nil {
		t.Fatal("no frequencies, no windows")
	}
}
