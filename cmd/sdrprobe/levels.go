package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/cmplx"
	"sort"
	"strconv"
	"strings"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

// spectrum is a rough bench check that real signal arrives: an averaged and
// a peak-held power spectrum (Hann window, radix-2 FFT) of the blocks seen,
// read at the requested frequencies against the median floor. It is a probe,
// not the airband DSP (fd-airband/dsp); it runs on the consumer
// goroutine, so leave -levels off when measuring CPU or drops.
type spectrum struct {
	n      int
	win    []float64
	buf    []complex128
	avg    []float64 // summed power per bin (FFT order: 0..n/2-1 positive, then negative)
	peak   []float64
	frames int
	fill   int
}

func newSpectrum(n int) *spectrum {
	s := &spectrum{n: n, win: make([]float64, n), buf: make([]complex128, n), avg: make([]float64, n), peak: make([]float64, n)}
	for i := range s.win {
		s.win[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n))
	}
	return s
}

// add feeds the samples of one block (cu8, cs16 or cf32), normalised to ±1.
func (s *spectrum) add(b *driver.Block) {
	bps := b.Format.BytesPerSample()
	for i := 0; i+bps <= len(b.Samples); i += bps {
		var re, im float64
		switch b.Format {
		case driver.FormatCU8:
			re, im = (float64(b.Samples[i])-127.5)/127.5, (float64(b.Samples[i+1])-127.5)/127.5
		case driver.FormatCS16:
			re = float64(int16(binary.LittleEndian.Uint16(b.Samples[i:]))) / 32768
			im = float64(int16(binary.LittleEndian.Uint16(b.Samples[i+2:]))) / 32768
		case driver.FormatCF32:
			re = float64(math.Float32frombits(binary.LittleEndian.Uint32(b.Samples[i:])))
			im = float64(math.Float32frombits(binary.LittleEndian.Uint32(b.Samples[i+4:])))
		default:
			return
		}
		s.buf[s.fill] = complex(re*s.win[s.fill], im*s.win[s.fill])
		s.fill++
		if s.fill == s.n {
			s.frame()
			s.fill = 0
		}
	}
}

func (s *spectrum) frame() {
	fft(s.buf)
	for k, v := range s.buf {
		p := real(v)*real(v) + imag(v)*imag(v)
		s.avg[k] += p
		s.peak[k] = math.Max(s.peak[k], p)
	}
	s.frames++
}

// fft is an in-place iterative radix-2 transform (len(x) a power of two).
func fft(x []complex128) {
	n := len(x)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j |= bit
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		w := cmplx.Exp(complex(0, -2*math.Pi/float64(size)))
		for start := 0; start < n; start += size {
			t := complex(1, 0)
			for k := 0; k < size/2; k++ {
				a, b := x[start+k], x[start+k+size/2]*t
				x[start+k], x[start+k+size/2] = a+b, a-b
				t *= w
			}
		}
	}
}

func db(p float64) float64 { return 10 * math.Log10(p+1e-30) }

// level is the reading at one frequency: the strongest bin within ±halfHz.
type level struct {
	hz            int64
	avgDB, peakDB float64
	floorDB       float64 // median of the averaged spectrum
	inBand        bool
}

// read returns one level per frequency for a capture at centre/rate.
func (s *spectrum) read(centre int64, rate int, freqs []int64, halfHz float64) []level {
	if s.frames == 0 {
		return nil
	}
	sorted := append([]float64(nil), s.avg...)
	sort.Float64s(sorted)
	floor := db(sorted[len(sorted)/2] / float64(s.frames))
	binHz := float64(rate) / float64(s.n)
	out := make([]level, 0, len(freqs))
	for _, f := range freqs {
		l := level{hz: f, floorDB: floor, avgDB: math.Inf(-1), peakDB: math.Inf(-1)}
		off := float64(f - centre)
		if math.Abs(off)+halfHz < float64(rate)/2 {
			l.inBand = true
			lo, hi := int(math.Round((off-halfHz)/binHz)), int(math.Round((off+halfHz)/binHz))
			for k := lo; k <= hi; k++ {
				if k == 0 { // DC spike of the zero-IF tuners
					continue
				}
				i := (k + s.n) % s.n
				l.avgDB = math.Max(l.avgDB, db(s.avg[i]/float64(s.frames)))
				l.peakDB = math.Max(l.peakDB, db(s.peak[i]))
			}
		}
		out = append(out, l)
	}
	return out
}

// parseFreqs reads "119.55,128.25" (MHz) into Hz.
func parseFreqs(s string) ([]int64, error) {
	if s == "" {
		return nil, nil
	}
	var out []int64
	for _, p := range strings.Split(s, ",") {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return nil, fmt.Errorf("frequency %q: %w", p, err)
		}
		out = append(out, int64(math.Round(v*1e6)))
	}
	return out, nil
}
