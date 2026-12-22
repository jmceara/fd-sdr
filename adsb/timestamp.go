package adsb

import "time"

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
type Gap struct {
	started bool
	seq     uint64
	end     int64 // CaptureNs at the end of the last block
	samples int   // of the last block
}

// Next takes the numbering, capture time and length of the next block and
// returns how many samples are missing before it, and whether the stream was
// interrupted at all. Blocks of one stream have one length, so a hole in the
// numbering is measured exactly; when it is not plausible (a device that was
// reopened skips one number, however long it took) the wall clock decides.
func (g *Gap) Next(seq uint64, captureNs int64, samples, rate int) (missing int64, cut bool) {
	defer func() {
		g.started, g.seq, g.samples = true, seq, samples
		g.end = captureNs + int64(samples)*int64(time.Second)/int64(rate)
	}()
	if !g.started || seq == g.seq+1 {
		return 0, false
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
