package channelizer

import (
	"fmt"
	"math"
	"testing"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp"
	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

// Benchmarks "1 FFT + C IFFT" (this bank) against "C mixers + FIR" (one
// full-rate NCO and one decimating FIR per channel), at typical airband
// rates. ns/sample is per input sample for all channels together; %core is the
// share of one core at that input rate.

const benchBlock = 16384 // one driver block of complex samples

type benchCase struct {
	name    string
	fs      float64
	offsets []float64
}

// spread returns n offsets 100 kHz (1.024 MS/s) or 200 kHz (2.048 MS/s) apart,
// each off the 125 Hz grid by an 8.33 kHz designator step.
func spread(fs float64, n int) []float64 {
	step := fs / 10.24
	out := make([]float64, n)
	for i := range out {
		out[i] = (float64(i)-float64(n-1)/2)*step/float64(max(1, n/8)) + 25e3/3
	}
	return out
}

func benchCases() []benchCase {
	return []benchCase{
		{"fs=1.024M/ch=1", 1.024e6, station1024[:1]},
		{"fs=1.024M/ch=2(station)", 1.024e6, station1024},
		{"fs=1.024M/ch=8", 1.024e6, spread(1.024e6, 8)},
		{"fs=2.048M/ch=1", 2.048e6, station2048[:1]},
		{"fs=2.048M/ch=3(station)", 2.048e6, station2048},
		{"fs=2.048M/ch=8", 2.048e6, spread(2.048e6, 8)},
		{"fs=2.048M/ch=16", 2.048e6, spread(2.048e6, 16)},
	}
}

func report(b *testing.B, fs float64) {
	ns := float64(b.Elapsed().Nanoseconds()) / float64(b.N) / benchBlock
	b.ReportMetric(ns, "ns/sample")
	b.ReportMetric(ns*fs/1e7, "%core")
}

// forImpls runs fn once per kernel implementation of this CPU (generic =
// scalar "before", sse2/avx2/neon = "after").
func forImpls(b *testing.B, name string, fn func(b *testing.B)) {
	prev := simd.Impl()
	defer simd.SetImpl(prev)
	for _, impl := range simd.Impls() {
		simd.SetImpl(impl)
		b.Run(name+"/"+impl, fn)
	}
}

func BenchmarkBank(b *testing.B) {
	for _, c := range benchCases() {
		forImpls(b, c.name, func(b *testing.B) {
			bank := newBank(b, c.fs)
			var sum complex64
			sink := func(_ *Channel, y []complex64) { sum += y[0] }
			for _, off := range c.offsets {
				if _, err := bank.AddChannel(ChannelSpec{OffsetHz: off}, sink); err != nil {
					b.Fatal(err)
				}
			}
			x := tone(benchBlock, c.fs, 1000, 0.5)
			b.ResetTimer()
			for b.Loop() {
				bank.Process(x)
			}
			report(b, c.fs)
		})
	}
}

// BenchmarkMixerFIR is the per-channel alternative: NCO at the input rate and
// a decimating FIR to the same 16 kHz. Its filter only needs to protect the
// passband from aliasing (stopband at rate − passband = 12 kHz, same 70 dB),
// so it is shorter than the bank's.
func BenchmarkMixerFIR(b *testing.B) {
	for _, c := range benchCases() {
		forImpls(b, c.name, func(b *testing.B) {
			cfg := DefaultConfig(c.fs)
			d := cfg.Decimation()
			rate := cfg.ChannelRate()
			taps, err := dsp.Lowpass(dsp.LowpassSpec{SampleRate: c.fs, PassbandHz: DefaultPassbandHz,
				TransitionHz: rate - 2*DefaultPassbandHz, AttenuationDB: DefaultAttenuationDB})
			if err != nil {
				b.Fatal(err)
			}
			type chain struct {
				nco *dsp.NCO
				fir *dsp.FIRDecimator
			}
			chains := make([]chain, len(c.offsets))
			for i, off := range c.offsets {
				nco, err := dsp.NewNCO(c.fs, -off)
				if err != nil {
					b.Fatal(err)
				}
				fir, err := dsp.NewFIRDecimator(taps, d)
				if err != nil {
					b.Fatal(err)
				}
				chains[i] = chain{nco, fir}
			}
			x := tone(benchBlock, c.fs, 1000, 0.5)
			mixed := make([]complex64, benchBlock)
			out := make([]complex64, benchBlock/d+1)
			b.ResetTimer()
			for b.Loop() {
				for _, ch := range chains {
					ch.nco.Process(mixed, x)
					ch.fir.Process(out, mixed)
				}
			}
			report(b, c.fs)
			b.ReportMetric(float64(len(taps)), "taps")
		})
	}
}

func ExampleBank() {
	bank, _ := New(DefaultConfig(2.048e6))
	ch, _ := bank.AddChannel(ChannelSpec{OffsetHz: 675e3}, func(c *Channel, y []complex64) {
		// y: 16 kHz complex baseband of the channel, valid during this call.
	})
	fmt.Println(bank.Config().ChannelRate(), bank.Config().Hop(), ch.Bin(), len(ch.Taps()))
	// Output: 16000 13312 5400 2285
}

// BenchmarkBins is the full spectrum of a pruned bank, completed on demand
// (discovery and RF health ask for it every 100 ms).
func BenchmarkBins(b *testing.B) {
	for _, fs := range []float64{1.024e6, 2.048e6} {
		b.Run(fmt.Sprintf("fs=%.3fM", fs/1e6), func(b *testing.B) {
			bank := newBank(b, fs)
			bank.Process(tone(benchBlock, fs, 1000, 0.5))
			bank.Bins()
			b.ResetTimer()
			for b.Loop() {
				bank.fullBins()
			}
		})
	}
}

// BenchmarkBinsRange is what active-frequency discovery asks of a pruned
// bank at 2.048 MS/s on each of its ticks: ±1 kHz bands (17 bins) on the
// 8.33 kHz raster across 80 % of the span.
func BenchmarkBinsRange(b *testing.B) {
	const fs = 2.048e6
	bank := newBank(b, fs)
	bank.Process(tone(benchBlock, fs, 1000, 0.5))
	n := bank.Config().FFTSize
	bins := make([]complex64, n)
	var k0s []int
	for hz := -0.4 * fs; hz <= 0.4*fs; hz += 8333.33 {
		k0s = append(k0s, (int(math.Round(hz*float64(n)/fs))-8+n)%n)
	}
	b.ResetTimer()
	for b.Loop() {
		for _, k := range k0s {
			bank.BinsRange(bins[k:min(k+17, n)], k)
		}
	}
}

// BenchmarkBinsBands is BenchmarkBinsRange through BinsBands (the bands
// visited by their row in the column spectra).
func BenchmarkBinsBands(b *testing.B) {
	const fs = 2.048e6
	bank := newBank(b, fs)
	bank.Process(tone(benchBlock, fs, 1000, 0.5))
	n := bank.Config().FFTSize
	bins := make([]complex64, n)
	var bands []Band
	for hz := -0.4 * fs; hz <= 0.4*fs; hz += 8333.33 {
		if k := (int(math.Round(hz*float64(n)/fs)) - 8 + n) % n; k+17 <= n {
			bands = append(bands, Band{K0: k, N: 17})
		}
	}
	b.ResetTimer()
	for b.Loop() {
		bank.BinsBands(bins, bands)
	}
}

// BenchmarkChannelRun is the per-channel work of one hop of a pruned bank
// (combine, inverse FFT, phase rotation), and of its parts.
func BenchmarkChannelRun(b *testing.B) {
	bank := newBank(b, 2.048e6)
	ch, err := bank.AddChannel(ChannelSpec{OffsetHz: 312e3 + 25e3/3}, nil)
	if err != nil {
		b.Fatal(err)
	}
	bank.Process(tone(benchBlock, 2.048e6, 1000, 0.5))
	b.Run("run", func(b *testing.B) {
		for b.Loop() {
			ch.run(bank)
		}
	})
	b.Run("combine", func(b *testing.B) {
		for b.Loop() {
			combine(bank.chBuf, bank.colZ, bank.split, bank.colN, bank.colStride, ch.k0, ch.wk, ch.resp.bins)
		}
	})
	b.Run("rotate", func(b *testing.B) {
		out := bank.chBuf[len(bank.chBuf)-len(ch.table):]
		base := phasor(12345)
		for b.Loop() {
			ch.rotate(out, base)
		}
	})
	b.Run("inverse", func(b *testing.B) {
		for b.Loop() {
			bank.inv.Inverse(bank.chBuf, bank.chBuf)
		}
	})
}

// BenchmarkProcessCU8 is the bank as the airband engine runs it at
// 2.048 MS/s: RTL-SDR bytes in, eight channels 200–250 kHz apart across
// 1.6 MHz (on the 25 kHz raster, so bin-aligned), and its parts: the bytes
// into the columns and the column FFTs of one hop.
func BenchmarkProcessCU8(b *testing.B) {
	const fs = 2.048e6
	src := make([]byte, 2*benchBlock)
	for i := range src {
		src[i] = byte(127 + 40*math.Sin(float64(i)*0.37))
	}
	k := [5]float32{1 / 127.5, -1, 1 / 127.5, 0, -1}
	offs := []float64{-775e3, -575e3, -325e3, -125e3, 125e3, 325e3, 575e3, 775e3}
	for _, nch := range []int{0, 1, 8} {
		b.Run(fmt.Sprintf("ch=%d", nch), func(b *testing.B) {
			bank := newBank(b, fs)
			for _, off := range offs[:nch] {
				if _, err := bank.AddChannel(ChannelSpec{OffsetHz: off}, func(*Channel, []complex64) {}); err != nil {
					b.Fatal(err)
				}
			}
			for b.Loop() {
				bank.ProcessCU8(src, k)
			}
			report(b, fs)
		})
	}
	b.Run("ch=8/share=8", func(b *testing.B) {
		bank := newBank(b, fs)
		bank.SetMomentShare(8)
		for _, off := range offs {
			if _, err := bank.AddChannel(ChannelSpec{OffsetHz: off}, func(*Channel, []complex64) {}); err != nil {
				b.Fatal(err)
			}
		}
		for b.Loop() {
			bank.ProcessCU8(src, k)
		}
		report(b, fs)
	})
	b.Run("convertNoMoments", func(b *testing.B) {
		bank := newBank(b, fs)
		n := bank.cfg.Hop()
		for b.Loop() {
			simd.CU8AffineColsNoMoments(bank.colIn, bank.colStride, bank.cfg.Overlap, src[:2*n], k)
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n)*fs/1e7, "%core")
	})
	b.Run("convert", func(b *testing.B) {
		bank := newBank(b, fs)
		n := bank.cfg.Hop()
		for b.Loop() {
			simd.CU8AffineCols(bank.colIn, bank.colStride, bank.cfg.Overlap, src[:2*n], k)
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n)*fs/1e7, "%core")
	})
	b.Run("colFFTs", func(b *testing.B) {
		bank := newBank(b, fs)
		cn, cs := bank.colN, bank.colStride
		for b.Loop() {
			for c := range bank.split {
				bank.colPlan.Forward(bank.colZ[c*cs:c*cs+cn], bank.colIn[c*cs:c*cs+cn])
			}
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(bank.cfg.Hop())*fs/1e7, "%core")
	})
}
