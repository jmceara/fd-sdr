package autogain

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

var hackrf = []driver.GainStage{{Name: "LNA", MaxDB: 40, StepDB: 8}, {Name: "AMP", MaxDB: 14, StepDB: 14}, {Name: "VGA", MaxDB: 62, StepDB: 2}}

func TestShareFillsFromTheAntenna(t *testing.T) {
	for _, c := range []struct{ db, lna, vga float64 }{{0, 0, 0}, {7, 0, 6}, {30, 24, 6}, {46, 40, 6}, {102, 40, 62}, {200, 40, 62}, {-5, 0, 0}} {
		g := Share(hackrf, c.db, "AMP")
		if g["LNA"] != c.lna || g["VGA"] != c.vga || g["AMP"] != 0 {
			t.Errorf("%g dB: %v", c.db, g)
		}
	}
	// A list in another order, a stage that attenuates, and no steps.
	lime := []driver.GainStage{{Name: "TIA", MaxDB: 12}, {Name: "LNA", MaxDB: 30}, {Name: "PGA", MinDB: -12, MaxDB: 19}}
	if g := Share(lime, 25); g["LNA"] != 30 || g["TIA"] != 7 || g["PGA"] != -12 {
		t.Errorf("%v", g)
	}
}

// chain is a receiver with 8 bits, a line at the centre that no gain changes, and noise that the gain raises.
func chain(gain, input float64, r *rand.Rand) []complex64 {
	x := make([]complex64, 4096)
	amp := math.Pow(10, (gain+input)/20)
	q := func(v float64) float32 { return float32(math.Round(min(max(v, -1), 1)*127) / 128) }
	for i := range x {
		x[i] = complex(q(0.028+amp*r.NormFloat64()), q(0.028+amp*r.NormFloat64()))
	}
	return x
}

func settle(f *Follower, input func(s int) float64, seconds int) (changes int) {
	r := rand.New(rand.NewPCG(1, 2))
	for s := range seconds * 2 {
		for range 8 {
			f.Observe(Peak(chain(f.Gain(), input(s/2), r), 1))
		}
		if _, changed := f.Decide(time.Duration(s) * time.Second / 2); changed {
			changes++
		}
	}
	return changes
}

func TestFollowerIsNotHeldByTheLineAtTheCentre(t *testing.T) {
	f := NewFollower(0, 102, 36)
	settle(f, func(int) float64 { return -90 }, 20)
	if f.Gain() < 55 || f.Gain() > 75 {
		t.Errorf("the noise of a weak antenna got %g dB", f.Gain())
	}
	if n := settle(f, func(int) float64 { return -90 }, 60); n > 1 {
		t.Errorf("%d changes with nothing changing", n)
	}
}

func TestFollowerLowersAtOnceAndWaitsToRaise(t *testing.T) {
	f := NewFollower(0, 102, 60)
	settle(f, func(int) float64 { return -40 }, 5)
	if f.Gain() > 32 {
		t.Errorf("a strong signal still has %g dB", f.Gain())
	}
	// A station that sends 13 s of each 15.
	low := f.Gain()
	n := settle(f, func(s int) float64 {
		if s%15 < 13 {
			return -40
		}
		return -75
	}, 60)
	if n > 1 || math.Abs(f.Gain()-low) > 6 {
		t.Errorf("%d changes, from %g to %g dB", n, low, f.Gain())
	}
	if f.Observe(0); f.Gain() < 0 {
		t.Error("below the least")
	}
}

func TestPeakLeavesTheMeanOut(t *testing.T) {
	x := []complex64{0.5, 0.5, 0.5, 0.5}
	if p := Peak(x, 1); p != 0 {
		t.Errorf("a line at the centre gave %g", p)
	}
	if Peak(nil, 4) != 0 {
		t.Error("nothing gave a level")
	}
}
