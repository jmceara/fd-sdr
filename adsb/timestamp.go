package adsb

import (
	"math"
	"time"
)

// TicksPerSecond is the resolution of the timestamps: the 12 MHz clock that
// Beast receivers use and multilateration expects.
const TicksPerSecond = 12_000_000

// clock counts the time of the samples in ticks. It only depends on how many
// samples the receiver produced, so it has the stability of the receiver's own
// oscillator; lost samples are added back so that it does not fall behind.
type clock struct {
	perSample int    // ticks per sample: 5 at 2.4 MS/s, 6 at 2.0 MS/s
	tick      uint64 // of the next sample to arrive
}

func (c *clock) advance(samples int) { c.tick += uint64(samples) * uint64(c.perSample) }

// Gap measures the samples lost between two blocks of a stream.
//
// Two things reveal a loss: a hole in the block numbers, and samples that
// arrive ever later than their count says although the numbers go on (the USB
// stack dropped them before the driver saw them). The arrival times jitter,
// but a delay that every block of a whole window shares is a loss.
type Gap struct {
	started bool
	seq     uint64
	end     int64 // CaptureNs at the end of the last block
	samples int   // of the last block

	// Lateness of the arrivals: base is the least of the last window, least
	// that of the current one, which has seen inWindow samples.
	first, elapsed int64 // CaptureNs of the first block, ns of signal since
	base, least    int64
	inWindow       int
	based          bool
}

const (
	lateWindow = 2 // seconds of signal
	lateLimit  = int64(25 * time.Millisecond)
)

// Next takes the numbering, capture time and length of the next block and
// returns how many samples are missing before it, and whether the stream was
// interrupted at all. Blocks of one stream have one length, so a hole in the
// numbering is measured exactly; when it is not plausible (a device that was
// reopened skips one number, however long it took) the wall clock decides.
// A loss without a hole is reported up to two windows (4 s) late.
func (g *Gap) Next(seq uint64, captureNs int64, samples, rate int) (missing int64, cut bool) {
	length := int64(samples) * int64(time.Second) / int64(rate)
	defer func() {
		if cut || !g.started {
			g.first, g.elapsed, g.inWindow, g.based = captureNs, 0, 0, false
			g.least = 0
		}
		g.started, g.seq, g.samples = true, seq, samples
		g.end = captureNs + length
		g.elapsed += length
		g.inWindow += samples
	}()
	if !g.started {
		return 0, false
	}
	if seq == g.seq+1 {
		return g.late(captureNs, rate)
	}
	if seq <= g.seq { // a new stream
		return 0, true
	}
	byCount := int64(seq-g.seq-1) * int64(g.samples)
	if captureNs != 0 {
		byClock := (captureNs - g.end) * int64(rate) / int64(time.Second)
		// The capture times jitter by some milliseconds; believe the count
		// unless they differ by more than a quarter of a second.
		if d := byClock - byCount; d > int64(rate)/4 {
			return byClock, true
		}
	}
	return byCount, true
}

// late looks for a delay that does not go away.
func (g *Gap) late(captureNs int64, rate int) (missing int64, cut bool) {
	if captureNs == 0 {
		return 0, false
	}
	g.least = min(g.least, captureNs-g.first-g.elapsed)
	if g.inWindow < lateWindow*rate {
		return 0, false
	}
	before, had := g.base, g.based
	g.base, g.based = g.least, true
	g.least, g.inWindow = math.MaxInt64, 0
	if d := g.base - before; had && d > lateLimit {
		return d * int64(rate) / int64(time.Second), true
	}
	return 0, false
}
