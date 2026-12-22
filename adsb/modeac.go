package adsb

// Mode A/C replies (ICAO Annex 10 Vol. IV §3.1.1.6): two framing pulses
// 20.3 µs apart, with twelve code pulses and one unused position between them
// every 1.45 µs, and the SPI pulse 4.35 µs after the last framing pulse. A
// pulse lasts 0.45 µs. There is no parity: garbled and imagined replies are
// kept out by asking for clean pulses and clean gaps, and still some pass. At
// 2.0 MS/s a pulse is shorter than a sample and the gaps are not clean, so it
// takes 2.4 MS/s.

const (
	slotTenths  = 174 // 1.45 µs in tenths of a tick
	slotF2      = 14  // position of the second framing pulse
	slotX       = 7   // never sent
	slotSPI     = 17  //
	replyTicks  = 18*slotTenths/10 + halfBit
	acThreshold = 3    // pulse amplitude over the noise mean
	acPresent   = 0.55 // of the framing pulses: at least this is a pulse
	acAbsent    = 0.35 // and at most this is none
)

// slotBit is the bit of the reply word each position carries: the word is
// 0 A4 A2 A1 0 B4 B2 B1 SPI C4 C2 C1 0 D4 D2 D1, the first bit highest.
var slotBit = [slotSPI + 1]uint16{1: 1 << 4, 2: 1 << 12, 3: 1 << 5, 4: 1 << 13, 5: 1 << 6, 6: 1 << 14,
	8: 1 << 8, 9: 1 << 0, 10: 1 << 9, 11: 1 << 1, 12: 1 << 10, 13: 1 << 2, slotSPI: 1 << 7}

type modeAC struct {
	pos  int    // first sample not searched
	busy uint64 // end tick of the last reply
	// spans are the start and end ticks of the Mode S messages of this block.
	spans [][2]uint64
}

// searchModeAC looks for replies that start before sample limit.
func (d *Demodulator) searchModeAC(base uint64, limit int) {
	per := d.clk.perSample
	floor := uint16(min(acThreshold*0.6*d.front.noise.mean*d.sensitivity, 65535))
	for j := max(d.ac.pos, 1); j < limit; j++ {
		// A framing pulse starts here: a rise, and its twin 20.3 µs later.
		if d.m[j] <= floor || d.m[j]>>1 < d.m[j-1] {
			continue
		}
		tick := base + uint64(j*per)
		if tick < d.ac.busy || d.inside(tick) {
			continue
		}
		f2 := (j*per + slotF2*slotTenths/10) / per
		if max(d.m[f2], d.m[f2+1]) <= floor {
			continue
		}
		d.readModeAC(base, j)
	}
	d.ac.pos = max(limit, 1)
	if n := len(d.ac.spans); n > 1 {
		d.ac.spans = append(d.ac.spans[:0], d.ac.spans[n-1])
	}
}

// inside reports whether tick is within a Mode S message just received.
func (d *Demodulator) inside(tick uint64) bool {
	for _, s := range d.ac.spans {
		if tick >= s[0] && tick < s[1] {
			return true
		}
	}
	return false
}

// magnitudeAt is the mean magnitude from tick t to t+n.
func (d *Demodulator) magnitudeAt(t, n int) float32 {
	per := d.clk.perSample
	var sum float32
	for k := t / per; k*per < t+n; k++ {
		sum += float32(d.m[k]) * float32(overlap(k*per, (k+1)*per, t, t+n))
	}
	return sum / float32(n)
}

func (d *Demodulator) readModeAC(base uint64, j int) {
	per := d.clk.perSample
	// The start is where both framing pulses are strongest.
	start, amp := 0, float32(0)
	for t := j*per - per/2; t < (j+1)*per; t++ {
		a := min(d.magnitudeAt(t, 5), d.magnitudeAt(t+slotF2*slotTenths/10, 5))
		if a > amp {
			start, amp = t, a
		}
	}
	noise := d.front.noise.mean
	if amp < acThreshold*noise*d.sensitivity {
		return
	}
	var word uint16
	var power float32
	n := 0
	for s := 0; s <= slotSPI; s++ {
		t := start + s*slotTenths/10
		v := d.magnitudeAt(t, 5)
		switch {
		case s == 0 || s == slotF2:
			if v > 2*amp {
				return
			}
		case v < acAbsent*amp+noise:
			v = 0
		case v < acPresent*amp || slotBit[s] == 0 || v > 2*amp:
			return
		default:
			word |= slotBit[s]
		}
		if v > 0 {
			power += v * v
			n++
		}
		// The gap after the position.
		if d.magnitudeAt(t+9, 5) > acAbsent*amp+noise {
			return
		}
	}
	f := &d.frame
	*f = Frame{Tick: base + uint64(start), Len: 2, DF: DFModeAC, Noise: d.front.noise.power()}
	f.Data[0], f.Data[1] = byte(word>>8), byte(word)
	f.Signal = float64(power) / float64(n) / (fullScale * fullScale)
	f.Discontinuity = d.cut
	d.cut = false
	d.ac.busy = f.Tick + replyTicks
	d.stats.ModeAC++
	d.emit(f)
}
