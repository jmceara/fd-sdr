// Package autogain steps the gain table of an 8-bit receiver from what the samples show, instead of leaving it
// to the tuner's AGC (which follows the strongest signal of the whole band and moves the noise floor of every
// channel). Over a window of stream time it looks at two things:
//
//   - clipping: the share of 8-bit components at 0 or 255. Above clipHigh the converter is overloaded: one step down.
//   - the noise floor: the quietest block's mean power. Below the converter's own quantisation noise plus
//     floorMarginDB, weak signals are lost in it: one step up, if nothing clipped.
//
// At most one step per window. After a step up the next window compares the floor with the one before: when it rose
// almost as much as the step, the noise is the antenna's and the tuner's, so the step is undone and no other is
// tried for a long while. After a step down no step up is tried for a while, so it does not oscillate.
package autogain

import (
	"math"
	"slices"
	"time"
)

// StartDB is where a controller starts when the caller has nothing better: starting low is the safe side.
const StartDB = 25.0

const (
	window        = 10 * time.Second
	upHold        = 2 * time.Minute
	clipHigh      = 1e-3 // 0.1 %
	clipLow       = 1e-5
	floorMarginDB = 10.0
	uselessRise   = 0.8
	ceilHold      = 15 * time.Minute
)

// adcNoiseDBFS is the quantisation noise of an 8-bit I/Q pair in the converter's full scale (±1 per component).
var adcNoiseDBFS = 10 * math.Log10(2*(1/127.5)*(1/127.5)/12)

// Stats counts the clipped components (0 or 255) of an 8-bit I/Q block and returns the mean power per complex
// sample in full-scale units.
func Stats(b []byte) (clipped int, power float64) {
	var sum float64
	for _, v := range b {
		if uint8(v+1) < 2 { // 255 -> 0, 0 -> 1
			clipped++
		}
		d := float64(v) - 127.5
		sum += d * d
	}
	if len(b) >= 2 {
		power = sum / (127.5 * 127.5) / float64(len(b)/2)
	}
	return clipped, power
}

// Controller decides the steps. The caller feeds it every block (or one in a few) and applies what Decide returns.
// Not safe for concurrent use.
type Controller struct {
	table []float64 // ascending dB
	idx   int

	winStart time.Duration
	upAfter  time.Duration
	clipped  uint64
	total    uint64
	floor    float64 // quietest block's power (full scale), 0 = none yet

	upFloorDB float64
	upStepDB  float64
	upJudge   bool
}

// New starts at the table entry nearest startDB; nil when the table has fewer than two entries.
func New(table []float64, startDB float64) *Controller {
	if len(table) < 2 {
		return nil
	}
	t := slices.Clone(table)
	slices.Sort(t)
	c := &Controller{table: t}
	for i, v := range t {
		if math.Abs(v-startDB) < math.Abs(t[c.idx]-startDB) {
			c.idx = i
		}
	}
	return c
}

// Gain is the gain in dB the controller wants set.
func (c *Controller) Gain() float64 { return c.table[c.idx] }

// Observe adds one block's statistics: clipped of total components, and its mean power.
func (c *Controller) Observe(clipped, total int, power float64) {
	c.clipped += uint64(clipped)
	c.total += uint64(total)
	if total > 0 && (c.floor == 0 || power < c.floor) {
		c.floor = max(power, 1e-20)
	}
}

// Decide runs at stream time now and returns the new gain when it takes a step.
func (c *Controller) Decide(now time.Duration) (db float64, step bool) {
	if now-c.winStart < window || c.total == 0 {
		return 0, false
	}
	clip := float64(c.clipped) / float64(c.total)
	floorDB := 10 * math.Log10(c.floor)
	c.winStart, c.clipped, c.total, c.floor = now, 0, 0, 0
	judge := c.upJudge
	c.upJudge = false
	switch {
	case clip > clipHigh && c.idx > 0:
		c.idx--
		c.upAfter = now + upHold
	case judge && c.idx > 0 && floorDB-c.upFloorDB >= uselessRise*c.upStepDB:
		c.idx--
		c.upAfter = now + ceilHold
	case clip < clipLow && floorDB < adcNoiseDBFS+floorMarginDB && c.idx < len(c.table)-1 && now >= c.upAfter:
		c.upFloorDB, c.upStepDB, c.upJudge = floorDB, c.table[c.idx+1]-c.table[c.idx], true
		c.idx++
	default:
		return 0, false
	}
	return c.Gain(), true
}
