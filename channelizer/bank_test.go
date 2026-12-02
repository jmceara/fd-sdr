package channelizer

import (
	"errors"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"sync"
	"testing"
)

// Test parameters of a typical airband setup:
// 1.024 MS/s and 2.048 MS/s, channels
// 118.00 119.55 119.75 122.40 128.25 130.55 133.75 134.00 MHz. They span
// 16 MHz, so a window only holds the ones within ±(fs − channel rate)/2.
var (
	// 2.048 MS/s centred on 118.875 MHz: 118.00, 119.55, 119.75.
	station2048 = []float64{-875e3, 675e3, 875e3}
	// 1.024 MS/s centred on 133.875 MHz: 133.75, 134.00.
	station1024 = []float64{-125e3, 125e3}
	// 8.33 kHz designator 118.010 (118.00833 MHz) at the 118.875 MHz centre:
	// not on a 125 Hz bin, exercises the residual NCO.
	offset833 = (118.0 + 1.0/120 - 118.875) * 1e6
)

func tone(n int, fs, f, amp float64) []complex64 {
	x := make([]complex64, n)
	for k := range x {
		s, c := math.Sincos(2 * math.Pi * math.Mod(f*float64(k)/fs, 1))
		x[k] = complex(float32(amp*c), float32(amp*s))
	}
	return x
}

func add(dst, src []complex64) {
	for i := range dst {
		dst[i] += src[i]
	}
}

// collect returns a sink that appends every baseband sample to *out.
func collect(out *[]complex64) Sink {
	return func(_ *Channel, y []complex64) { *out = append(*out, y...) }
}

func newBank(t testing.TB, fs float64) *Bank {
	t.Helper()
	b, err := New(DefaultConfig(fs))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func rms(y []complex64) float64 {
	var s float64
	for _, v := range y {
		s += float64(real(v)*real(v) + imag(v)*imag(v))
	}
	return math.Sqrt(s / float64(len(y)))
}

func db(x float64) float64 { return 20 * math.Log10(max(x, 1e-20)) }

func TestDefaultConfig(t *testing.T) {
	cases := []struct {
		fs         float64
		n, overlap int
		rate       float64
	}{
		{2.048e6, 16384, 3072, 16000},
		{1.024e6, 8192, 1536, 16000},
		{2.4e6, 16384, 3072, 18750},
		{3e6, 16384, 3072, 23437.5},
	}
	for _, c := range cases {
		b := newBank(t, c.fs)
		got := b.Config()
		if got.FFTSize != c.n || got.ChannelSize != 128 || got.Overlap != c.overlap || got.ChannelRate() != c.rate {
			t.Errorf("fs=%v: %+v rate=%v", c.fs, got, got.ChannelRate())
		}
		// The 10 kHz voice filter of a 25 kHz channel (passband 5/16 of the
		// channel rate) must fit the default overlap.
		if _, err := b.AddChannel(ChannelSpec{PassbandHz: c.rate * 5 / 16}, nil); err != nil {
			t.Errorf("fs=%v: widest default channel: %v", c.fs, err)
		}
	}
}

func TestConfig_Invalid(t *testing.T) {
	bad := []Config{
		{SampleRate: 0, FFTSize: 1024, ChannelSize: 64},
		{SampleRate: 1e6, FFTSize: 1000, ChannelSize: 64},
		{SampleRate: 1e6, FFTSize: 1024, ChannelSize: 1024},
		{SampleRate: 1e6, FFTSize: 1024, ChannelSize: 64, Overlap: 100}, // not a multiple of D=16
		{SampleRate: 1e6, FFTSize: 1024, ChannelSize: 64, Overlap: 1024},
	}
	for _, c := range bad {
		if _, err := New(c); !errors.Is(err, ErrConfig) {
			t.Errorf("%+v: err=%v", c, err)
		}
	}
}

func TestAddChannel_Invalid(t *testing.T) {
	b := newBank(t, 2.048e6)
	if _, err := b.AddChannel(ChannelSpec{OffsetHz: 1.02e6}, nil); !errors.Is(err, ErrChannel) {
		t.Errorf("offset past the band edge: %v", err)
	}
	if _, err := b.AddChannel(ChannelSpec{PassbandHz: 9000}, nil); !errors.Is(err, ErrChannel) {
		t.Errorf("passband past the channel Nyquist: %v", err)
	}
	if _, err := b.AddChannel(ChannelSpec{PassbandHz: 7990, AttenuationDB: 100}, nil); !errors.Is(err, ErrFilterTooLong) {
		t.Errorf("10 Hz transition: %v", err)
	}
	small, _ := New(Config{SampleRate: 2.048e6, FFTSize: 16384, ChannelSize: 128, Overlap: 1024})
	if _, err := small.AddChannel(ChannelSpec{}, nil); !errors.Is(err, ErrFilterTooLong) {
		t.Errorf("default filter with a 1024-sample overlap: %v", err)
	}
}

// settle drops the outputs that still see the zero history before the first
// block (filter length / D).
func settle(c *Channel, cfg Config) int {
	return len(c.Taps())/cfg.Decimation() + 1
}

// A tone at the channel centre comes out as a constant (DC) of the same
// amplitude (the other channels' tones present at the same time), with and without a residual offset, at both station rates.
func TestToneAtChannelCentreIsDC(t *testing.T) {
	type tc struct {
		fs      float64
		offsets []float64
	}
	for _, c := range []tc{{2.048e6, append(append([]float64{}, station2048...), offset833)}, {1.024e6, station1024}} {
		b := newBank(t, c.fs)
		cfg := b.Config()
		outs := make([][]complex64, len(c.offsets))
		x := make([]complex64, 12*cfg.Hop())
		for i, off := range c.offsets {
			if _, err := b.AddChannel(ChannelSpec{OffsetHz: off}, collect(&outs[i])); err != nil {
				t.Fatal(err)
			}
			add(x, tone(len(x), c.fs, off, 0.1+0.1*float64(i)))
		}
		b.Process(x)
		for i, ch := range b.Channels() {
			want := 0.1 + 0.1*float64(i)
			y := outs[i][settle(ch, cfg):]
			ref := y[0]
			var worst float64
			for _, v := range y {
				worst = max(worst, cmplx.Abs(complex128(v-ref)))
			}
			// Drift budget: −60 dB of the strongest tone (0.4), which also sits
			// 8.33 kHz from the 118.00 channel (adjacent-channel leakage).
			if math.Abs(cmplx.Abs(complex128(ref))-want) > want*1e-3 || worst > 4e-4 {
				t.Errorf("fs=%v off=%v residual=%v: |dc|=%v want %v, drift %v", c.fs, ch.Spec().OffsetHz,
					ch.ResidualHz(), cmplx.Abs(complex128(ref)), want, worst)
			}
		}
	}
}

// A tone 1 kHz above the channel centre rotates at exactly +1 kHz in the
// baseband, with no phase jump at hop boundaries (block re-reference).
func TestToneOffset_PhaseContinuousAcrossHops(t *testing.T) {
	for _, fs := range []float64{2.048e6, 1.024e6} {
		for _, off := range []float64{offset833, -125e3, 333333, 125e3 + 62.5} {
			if math.Abs(off)+8000 > fs/2 {
				continue
			}
			b := newBank(t, fs)
			cfg := b.Config()
			var y []complex64
			ch, err := b.AddChannel(ChannelSpec{OffsetHz: off}, collect(&y))
			if err != nil {
				t.Fatal(err)
			}
			b.Process(tone(9*cfg.Hop(), fs, off+1000, 0.5))
			want := 2 * math.Pi * 1000 / cfg.ChannelRate()
			for i := settle(ch, cfg) + 1; i < len(y); i++ {
				d := cmplx.Phase(complex128(y[i] * complex(real(y[i-1]), -imag(y[i-1]))))
				if math.Abs(d-want) > 1e-3 {
					t.Fatalf("fs=%v off=%v: step %d = %v rad, want %v (hop boundary every %d)", fs, off, i, d, want,
						cfg.Hop()/cfg.Decimation())
				}
			}
		}
	}
}

// Tones in the neighbouring channels (25 kHz and 8.33 kHz away) are rejected
// by at least 60 dB relative to the same tone in the channel.
func TestAdjacentChannelRejection(t *testing.T) {
	for _, fs := range []float64{2.048e6, 1.024e6} {
		centre := station1024[0]
		cfg := DefaultConfig(fs)
		for _, delta := range []float64{25e3, -25e3, 25e3 / 3, -25e3 / 3, 12.5e3} {
			level := func(f float64) float64 {
				b, _ := New(cfg)
				var y []complex64
				ch, err := b.AddChannel(ChannelSpec{OffsetHz: centre}, collect(&y))
				if err != nil {
					t.Fatal(err)
				}
				b.Process(tone(10*cfg.Hop(), fs, f, 0.5))
				return rms(y[settle(ch, cfg):])
			}
			in, adj := level(centre+500), level(centre+delta)
			r := db(in) - db(adj)
			t.Logf("fs=%v neighbour %+.0f Hz: %.1f dB", fs, delta, r)
			if r < 60 {
				t.Errorf("fs=%v: neighbour at %+.0f Hz rejected by %.1f dB, want ≥ 60", fs, delta, r)
			}
		}
	}
}

// The bank equals the direct computation — mix by the bin, convolve with the
// channel taps, keep every D-th sample, residual NCO — in float64, for a mix
// of in-band and far-away tones (error ≤ −60 dB of the signal).
func TestMatchesDirectReference(t *testing.T) {
	fs := 2.048e6
	b := newBank(t, fs)
	cfg := b.Config()
	off := offset833
	var y []complex64
	ch, err := b.AddChannel(ChannelSpec{OffsetHz: off}, collect(&y))
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 2))
	x := make([]complex64, 5*cfg.Hop())
	for range 12 {
		add(x, tone(len(x), fs, off+(r.Float64()*2-1)*7000, 0.05*r.Float64()))
	}
	add(x, tone(len(x), fs, off+200e3, 0.5))
	add(x, tone(len(x), fs, -off, 0.5))
	// Feed in odd pieces: the result must not depend on the split.
	for p := x; len(p) > 0; {
		n := min(len(p), 1234)
		b.Process(p[:n])
		p = p[n:]
	}

	d, n, k0 := cfg.Decimation(), int64(cfg.FFTSize), int64(ch.Bin())
	taps := ch.Taps()
	var errPow, sigPow float64
	for j := range y {
		g := j * d
		var acc complex128
		for k, h := range taps {
			idx := g - k
			if idx < 0 {
				break
			}
			p := ((k0*int64(idx))%n + n) % n
			s, c := math.Sincos(-2 * math.Pi * float64(p) / float64(n))
			acc += complex(float64(h), 0) * complex128(x[idx]) * complex(c, s)
		}
		s, c := math.Sincos(-2 * math.Pi * math.Mod(ch.ResidualHz()*float64(g)/fs, 1))
		acc *= complex(c, s)
		e := complex128(y[j]) - acc
		errPow += real(e)*real(e) + imag(e)*imag(e)
		sigPow += real(acc)*real(acc) + imag(acc)*imag(acc)
	}
	rel := 10 * math.Log10(errPow/sigPow)
	t.Logf("error vs direct reference %.1f dB", rel)
	if rel > -60 {
		t.Fatalf("error vs direct reference %.1f dB, want ≤ −60", rel)
	}
	if want := 5 * cfg.Hop() / d; len(y) != want {
		t.Fatalf("outputs=%d want %d", len(y), want)
	}
}

func TestReset_RestartsIdentically(t *testing.T) {
	b := newBank(t, 1.024e6)
	cfg := b.Config()
	var y []complex64
	if _, err := b.AddChannel(ChannelSpec{OffsetHz: 100e3 + 37}, collect(&y)); err != nil {
		t.Fatal(err)
	}
	x := tone(3*cfg.Hop(), 1.024e6, 101e3, 0.3)
	b.Process(x)
	first := append([]complex64(nil), y...)
	y = y[:0]
	b.Reset()
	b.Process(x)
	for i := range first {
		if first[i] != y[i] {
			t.Fatalf("sample %d differs after Reset: %v vs %v", i, first[i], y[i])
		}
	}
}

// Channels come and go from another goroutine while the bank runs (-race);
// a removed channel stops receiving, an added one works from its first hop.
func TestAddRemoveWhileRunning(t *testing.T) {
	fs := 2.048e6
	b := newBank(t, fs)
	cfg := b.Config()
	x := tone(cfg.Hop()/2, fs, station2048[1]+500, 0.5)
	var mu sync.Mutex
	got := map[*Channel]int{}
	sink := func(c *Channel, y []complex64) {
		mu.Lock()
		got[c] += len(y)
		mu.Unlock()
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				b.Process(x)
			}
		}
	}()
	var live []*Channel
	for i := range 40 {
		c, err := b.AddChannel(ChannelSpec{OffsetHz: station2048[i%3] + float64(i)*1000}, sink)
		if err != nil {
			t.Fatal(err)
		}
		live = append(live, c)
		if i%3 == 2 {
			if !b.RemoveChannel(live[0]) {
				t.Fatal("remove failed")
			}
			live = live[1:]
		}
	}
	close(stop)
	<-done
	if len(b.Channels()) != len(live) {
		t.Fatalf("channels=%d want %d", len(b.Channels()), len(live))
	}
	if b.RemoveChannel(&Channel{}) {
		t.Fatal("removed a channel that is not in the bank")
	}
	// After the runner stopped, a removed channel gets nothing more.
	mu.Lock()
	before := len(got)
	counts := map[*Channel]int{}
	for c, n := range got {
		counts[c] = n
	}
	mu.Unlock()
	removed := &Channel{}
	for c := range counts {
		if c.removed.Load() {
			removed = c
			break
		}
	}
	for range 4 {
		b.Process(x)
	}
	mu.Lock()
	defer mu.Unlock()
	if removed.resp != nil && got[removed] != counts[removed] {
		t.Fatalf("removed channel still receives: %d → %d", counts[removed], got[removed])
	}
	for _, c := range live {
		if got[c] == 0 {
			t.Fatalf("live channel %v received nothing (%d channels seen before)", c.Spec().OffsetHz, before)
		}
	}
}

func TestProcess_ZeroAllocs16Channels(t *testing.T) {
	fs := 2.048e6
	b := newBank(t, fs)
	var total int
	sink := func(_ *Channel, y []complex64) { total += len(y) }
	for i := range 16 {
		if _, err := b.AddChannel(ChannelSpec{OffsetHz: -800e3 + float64(i)*100e3 + 25e3/3}, sink); err != nil {
			t.Fatal(err)
		}
	}
	x := tone(16384, fs, 1000, 0.5)
	if n := testing.AllocsPerRun(10, func() { b.Process(x) }); n != 0 {
		t.Fatalf("allocs=%v", n)
	}
	if total == 0 {
		t.Fatal("no output")
	}
}
