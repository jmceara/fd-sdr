package autogain

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// Share splits a gain among the stages of a receiver so that the stages nearest to the antenna get all they can take
// before the next one gets any: the noise of a chain is almost that of its first stages, so the same total is quieter
// this way. A low-noise amplifier ("LNA…") comes first, whatever the order of the list, and the others follow in it.
// What the steps of the first stages leave over goes to the finer ones after them. Stages in rest stay at their least,
// for a switched amplifier that only the operator turns on. Below the least total every stage is at its least, and
// above the most, at its most.
func Share(stages []driver.GainStage, db float64, rest ...string) map[string]float64 {
	out := make(map[string]float64, len(stages))
	left := db
	for _, s := range stages {
		out[s.Name] = s.MinDB
		left -= s.MinDB
	}
	for _, s := range ordered(stages) {
		if slices.Contains(rest, s.Name) || left <= 0 {
			continue
		}
		up := min(left, s.MaxDB-s.MinDB)
		if s.StepDB > 0 {
			up = math.Floor(up/s.StepDB+1e-9) * s.StepDB
		}
		out[s.Name] = s.MinDB + up
		left -= up
	}
	return out
}

func ordered(stages []driver.GainStage) []driver.GainStage {
	list := slices.Clone(stages)
	first := func(s driver.GainStage) int {
		if strings.HasPrefix(strings.ToUpper(s.Name), "LNA") {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(list, func(a, b driver.GainStage) int { return first(a) - first(b) })
	return list
}

const (
	// The highest level of a window is kept between these, in dB of full scale. Noise peaks some 13 dB above its
	// power, so at the lower one it is still well over the steps of an 8-bit converter.
	keepLow, keepHigh = -22.0, -6.0
	aim               = -14.0
	mostUp, mostDown  = 12.0, 12.0
	saturated         = -1.0
	// After lowering it, how long the level has to stay low before the gain goes up again: longer than the pauses of
	// a strong station that comes and goes, so that the noise floor does not go up and down with it.
	followHold = 20 * time.Second
)

// Follower keeps the strongest signal of a receiver of any resolution inside the range of its converter, by one gain
// for the whole chain (see [Share]). It moves in a few looks and then stays: the window that it accepts is wide.
//
// The line that many receivers have at the centre is not a signal. Its level does not follow the gain, and taken for
// one it would hold the gain down for good, so each run of samples is measured from its own mean.
//
// Not safe for concurrent use.
type Follower struct {
	low, high float64
	gain      float64
	peak      float64
	seen      bool
	upAfter   time.Duration
	lowered   bool
}

// NewFollower starts at the gain start, in the range of the chain from low to high dB.
func NewFollower(low, high, start float64) *Follower {
	return &Follower{low: low, high: high, gain: min(max(start, low), high)}
}

// Gain is the gain wanted now.
func (f *Follower) Gain() float64 { return f.gain }

// Observe adds the peak of a run of samples, as [Peak] gives it.
func (f *Follower) Observe(peak float64) { f.peak, f.seen = max(f.peak, peak), true }

// Decide looks at what was observed since the last call, at stream time now, and tells whether the gain changes.
func (f *Follower) Decide(now time.Duration) (db float64, changed bool) {
	if !f.seen {
		return f.gain, false
	}
	level := 20 * math.Log10(max(f.peak, 1e-9))
	f.peak, f.seen = 0, false
	want := f.gain
	switch {
	case level > keepHigh:
		step := min(level-aim, mostDown)
		if level >= saturated {
			step = mostDown // How far above it is cannot be seen.
		}
		want -= step
		f.upAfter, f.lowered = now+followHold, true
	case level >= keepLow:
		if f.lowered {
			f.upAfter = now + followHold
		}
	case now >= f.upAfter:
		want += min(aim-level, mostUp)
		f.lowered = false
	}
	want = min(max(want, f.low), f.high)
	if want == f.gain {
		return f.gain, false
	}
	f.gain = want
	return want, true
}

// Peak is the highest level of a run of samples, one of every so many looked at, measured from the mean of the run:
// 1 is the full scale.
func Peak(x []complex64, every int) float64 {
	every = max(every, 1)
	var sum complex64
	n := 0
	for i := 0; i < len(x); i += every {
		sum += x[i]
		n++
	}
	if n == 0 {
		return 0
	}
	mean := sum / complex(float32(n), 0)
	var peak float32
	for i := 0; i < len(x); i += every {
		d := x[i] - mean
		peak = max(peak, abs32(real(d)), abs32(imag(d)))
	}
	return float64(peak)
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
