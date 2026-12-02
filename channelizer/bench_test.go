package channelizer

import (
	"fmt"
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
