package adsb

import (
	"encoding/binary"
	"math"
	"slices"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/dsp/simd"
)

// fullScale is the magnitude of a full-scale sine wave: 0 dBFS.
const fullScale = 127.5 * simd.Mag8Scale

// frontEnd turns IQ of any format into magnitudes, removes the DC offset of
// the receiver and follows the noise.
type frontEnd struct {
	format   driver.Format
	dcRemove bool

	dcI, dcQ float32 // estimate, LSB of the 8-bit scale
	zI, zQ   uint16  // the same for the kernel
	dcN      int
	dcSumI   uint64
	dcSumQ   uint64
	dcSettle bool

	noise noiseFloor

	meter *meter // nil unless the gain is steered
	tick  uint64 // of the next sample, kept only for the meter
	per   uint64 // ticks per sample
}

// zero8 is the byte value of zero in offset binary.
const zero8 = 127.5

func (f *frontEnd) init(format driver.Format, dcRemove bool) {
	f.format, f.dcRemove = format, dcRemove
	f.dcI, f.dcQ = zero8, zero8
	f.zI, f.zQ = simd.DC8(zero8), simd.DC8(zero8)
	f.noise.reset()
}

// noiseRun is how many samples one noise observation averages (107 µs at
// 2.4 MS/s, about one long message).
const noiseRun = 256

// convert writes the magnitudes of len(dst) samples.
func (f *frontEnd) convert(dst []uint16, src []byte) {
	bps := f.format.BytesPerSample()
	for len(dst) > 0 {
		n := min(noiseRun, len(dst))
		var sum uint64
		switch f.format {
		case driver.FormatCU8:
			sum = simd.MagnitudeCU8(dst[:n], src, f.zI, f.zQ)
			if f.dcRemove && f.noise.runs%dcEvery == 0 {
				f.observeDC(src[:2*n])
			}
		case driver.FormatCS16:
			for i := range dst[:n] {
				x := float32(int16(binary.LittleEndian.Uint16(src[4*i:])))
				y := float32(int16(binary.LittleEndian.Uint16(src[4*i+2:])))
				dst[i] = magFloat(x, y, fullScale/32768)
				sum += uint64(dst[i])
			}
		case driver.FormatCF32:
			for i := range dst[:n] {
				x := math.Float32frombits(binary.LittleEndian.Uint32(src[8*i:]))
				y := math.Float32frombits(binary.LittleEndian.Uint32(src[8*i+4:]))
				dst[i] = magFloat(x, y, fullScale)
				sum += uint64(dst[i])
			}
		}
		if n == noiseRun {
			f.noise.observe(uint32(sum))
			if f.meter != nil {
				f.meter.observe(uint32(sum), f.tick)
			}
		}
		f.tick += uint64(n) * f.per
		dst, src = dst[n:], src[n*bps:]
	}
}

func magFloat(x, y, scale float32) uint16 {
	r := float32(math.Sqrt(float64(x*x+y*y)))*scale + 0.5
	if !(r < simd.Mag8Max) { // also NaN
		return simd.Mag8Max
	}
	return uint16(r)
}

// dcEvery: observeDC sees one run in so many.
const dcEvery = 64

// observeDC averages the bytes of some runs; about four times per second the
// estimate follows. The messages do not disturb it: their carrier
// is off the centre and averages out.
func (f *frontEnd) observeDC(src []byte) {
	for i := 0; i+1 < len(src); i += 2 {
		f.dcSumI += uint64(src[i])
		f.dcSumQ += uint64(src[i+1])
	}
	f.dcN += len(src) / 2
	if f.dcN < 32*noiseRun {
		return
	}
	mi, mq := float32(f.dcSumI)/float32(f.dcN), float32(f.dcSumQ)/float32(f.dcN)
	f.dcSumI, f.dcSumQ, f.dcN = 0, 0, 0
	if f.dcSettle {
		mi, mq = f.dcI+(mi-f.dcI)/8, f.dcQ+(mq-f.dcQ)/8
	}
	f.dcSettle = true
	f.dcI, f.dcQ = mi, mq
	f.zI, f.zQ = simd.DC8(mi), simd.DC8(mq)
}

func abs32(x float32) float32 { return max(x, -x) }

// noiseFloor estimates the mean magnitude of the noise between messages: the
// runs without a message are the quiet ones, so it takes a low quantile of the
// last runs and corrects for the choice. Half of the time may be busy and the
// estimate still stands.
type noiseFloor struct {
	ring [128]uint32
	n    int
	runs uint64
	mean float32 // magnitude units; 0 until the first estimate
}

const (
	noiseEvery    = 128   // runs between two estimates
	noiseFirst    = 32    // the first one comes sooner
	noiseQuantile = 5     // the lowest 1/5
	noiseBias     = 1.028 // mean of Rayleigh runs of 256 over their 20 % quantile
	noiseLeast    = 3     // magnitude units: a dead input still has a level
)

func (n *noiseFloor) reset() { n.n, n.runs, n.mean = 0, 0, 0 }

func (n *noiseFloor) observe(sum uint32) {
	n.ring[n.runs%uint64(len(n.ring))] = sum
	n.runs++
	n.n = min(n.n+1, len(n.ring))
	if n.runs%noiseEvery != 0 && n.runs != noiseFirst {
		return
	}
	s := n.ring
	v := s[:n.n]
	slices.Sort(v)
	q := max(float32(v[len(v)/noiseQuantile])/noiseRun*noiseBias, noiseLeast)
	if n.runs <= noiseEvery {
		n.mean = q
	} else {
		n.mean += (q - n.mean) / 2
	}
}

// power is the mean noise power relative to full scale. The magnitude of
// complex Gaussian noise is Rayleigh distributed: E[m²] = 4/π·E[m]².
func (n *noiseFloor) power() float64 {
	m := float64(n.mean) / fullScale
	return m * m * 4 / math.Pi
}
