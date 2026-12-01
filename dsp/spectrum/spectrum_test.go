package spectrum

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp"
	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

func toneAt(n int, f, amp float64) []complex64 {
	x := make([]complex64, n)
	for k := range x {
		s, c := math.Sincos(2 * math.Pi * f * float64(k))
		x[k] = complex(float32(amp*c), float32(amp*s))
	}
	return x
}

func TestQuantizeDB_Range(t *testing.T) {
	cases := map[float32]uint8{0: 240, -120: 0, -130: 0, 7.5: 255, 50: 255, -60.2: 120, -60.3: 119}
	for in, want := range cases {
		if got := QuantizeDB(in); got != want {
			t.Errorf("QuantizeDB(%v)=%d want %d", in, got, want)
		}
	}
	if QuantizeDB(float32(math.NaN())) != 0 || DequantizeDB(240) != 0 {
		t.Fatal("NaN / dequantize")
	}
	dst := make([]uint8, 2)
	Quantize(dst, []float32{0, -120, 5})
	if dst[0] != 240 || dst[1] != 0 {
		t.Fatalf("Quantize %v", dst)
	}
}

func TestReduceMax_KeepsPeaks(t *testing.T) {
	src := make([]uint8, 1000)
	src[537] = 200
	dst := make([]uint8, 7)
	ReduceMax(dst, src)
	if slices.Max(dst) != 200 || dst[537*7/1000] != 200 {
		t.Fatalf("peak lost %v", dst)
	}
	same := make([]uint8, 1000)
	ReduceMax(same, src)
	if !slices.Equal(same, src) {
		t.Fatal("equal width must copy")
	}
	long := make([]uint8, 2000)
	ReduceMax(long, src)
	if slices.Max(long) != 0 {
		t.Fatal("longer dst must stay untouched")
	}
}

func TestNoiseFloor_IsMedian(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{1, 2, 3, 10, 1001, 4096} {
		x := make([]float32, n)
		for i := range x {
			x[i] = float32(r.NormFloat64())
		}
		x[0] = 1e9 // carriers do not move it
		scratch := make([]float32, n)
		got := NoiseFloor(x, scratch)
		s := slices.Clone(x)
		slices.Sort(s)
		if got != s[n/2] {
			t.Fatalf("n=%d got %v want %v", n, got, s[n/2])
		}
	}
	if !math.IsInf(float64(NoiseFloor(nil, nil)), -1) {
		t.Fatal("empty")
	}
}

func TestEngine_ToneLevelPositionAndRate(t *testing.T) {
	const n, fs = 1024, 1024000
	for _, w := range []dsp.Window{dsp.WindowRectangular, dsp.WindowHann, dsp.WindowBlackmanHarris} {
		e, err := NewEngine(Config{Size: n, Window: w, SampleRate: fs, FPS: 100})
		if err != nil {
			t.Fatal(err)
		}
		if e.Stride() != 10240 {
			t.Fatalf("stride %d", e.Stride())
		}
		x := toneAt(fs/10, 100.0/n, 0.25) // bin +100, 0.1 s → 10 frames
		frames := 0
		e.Process(x, func(f *Frame) {
			frames++
			i := slices.Index(f.DBFS, slices.Max(f.DBFS))
			if i != n/2+100 || math.Abs(float64(f.DBFS[i])-20*math.Log10(0.25)) > 0.01 {
				t.Fatalf("%v: peak %d at %.2f dBFS", w, i, f.DBFS[i])
			}
			if f.OffsetHz(i) != 100000 {
				t.Fatalf("offset %v", f.OffsetHz(i))
			}
		})
		if frames != 10 {
			t.Fatalf("%v frames %d", w, frames)
		}
	}
	if _, err := NewEngine(Config{Size: 1000, SampleRate: 1, FPS: 1}); err == nil {
		t.Fatal("size 1000 accepted")
	}
}

func TestEngine_NoiseLevelAndFloor(t *testing.T) {
	const n = 2048
	r := rand.New(rand.NewPCG(3, 4))
	x := make([]complex64, 64*n)
	const sigma2 = 0.01 // total power
	for i := range x {
		x[i] = complex(float32(r.NormFloat64()*math.Sqrt(sigma2/2)), float32(r.NormFloat64()*math.Sqrt(sigma2/2)))
	}
	e, _ := NewEngine(Config{Size: n, Window: dsp.WindowHann, SampleRate: n * 10, FPS: 10})
	avg, _ := NewAverager(AverageConfig{Mode: AverageBlock, Count: 32, TauMs: 1000}, n)
	var floor float32
	var mean float64
	got := 0
	e.Process(x, func(f *Frame) {
		if db, fl, ok := avg.Push(f.Power, 0.1); ok {
			floor = fl
			for _, v := range db {
				mean += math.Pow(10, float64(v)/10)
			}
			mean /= n
			got++
		}
	})
	want := sigma2 * dsp.WindowHann.ENBW() / n
	if got != 2 || math.Abs(10*math.Log10(mean/want)) > 0.3 {
		t.Fatalf("published %d, mean %.2f dB vs %.2f dB", got, 10*math.Log10(mean), 10*math.Log10(want))
	}
	if math.Abs(float64(floor)-10*math.Log10(want)) > 0.5 {
		t.Fatalf("floor %.2f vs %.2f", floor, 10*math.Log10(want))
	}
}

func TestAverager_Exponential(t *testing.T) {
	a, _ := NewAverager(AverageConfig{Mode: AverageExponential, Count: 8, TauMs: 100}, 4)
	db, _, ok := a.Push([]float32{1, 1, 1, 1}, 0.1)
	if !ok || db[0] != 0 {
		t.Fatalf("first spectrum seeds: %v", db)
	}
	db, _, _ = a.Push([]float32{0, 0, 0, 0}, 0.1) // alpha = 1 − e^-1
	if math.Abs(float64(db[0])-10*math.Log10(math.Exp(-1))) > 1e-4 {
		t.Fatalf("decay %v", db[0])
	}
	if _, _, ok := a.Push([]float32{1}, 0.1); ok {
		t.Fatal("wrong size accepted")
	}
	if a.SetConfig(AverageConfig{Count: 1, TauMs: 1000}) == nil {
		t.Fatal("count 1 accepted")
	}
}

func TestPowerFromBins_Shift(t *testing.T) {
	bins := []complex64{1, 2, 3, 4}
	p := make([]float32, 4)
	PowerFromBins(p, bins, 1)
	if !slices.Equal(p, []float32{9, 16, 1, 4}) {
		t.Fatalf("%v", p)
	}
	db := make([]float32, 2)
	ToDBFS(db, []float32{0, 1})
	if db[0] != DBFSFloor || db[1] != 0 {
		t.Fatalf("%v", db)
	}
}

// BenchmarkFrame8192 measures one full frame: window, FFT 8192, power, dBFS,
// exponential average, median floor, quantise and reduce to 1000 columns.
func BenchmarkFrame8192(b *testing.B) {
	const n = 8192
	e, _ := NewEngine(Config{Size: n, Window: dsp.WindowBlackmanHarris, SampleRate: n * 20, FPS: 20})
	a, _ := NewAverager(AverageConfig{Mode: AverageExponential, Count: 8, TauMs: 500}, n)
	out := make([]uint8, n)
	red := make([]uint8, 1000)
	x := toneAt(n, 0.1, 0.5)
	fn := func(f *Frame) {
		db, _, _ := a.Push(f.Power, 0.05)
		Quantize(out, db)
		ReduceMax(red, out)
	}
	prev := simd.Impl()
	defer simd.SetImpl(prev)
	for _, impl := range simd.Impls() {
		simd.SetImpl(impl)
		b.Run(impl, func(b *testing.B) {
			for b.Loop() {
				e.Process(x, fn)
			}
		})
	}
}

func TestEngine_ZeroAllocs(t *testing.T) {
	e, _ := NewEngine(Config{Size: 4096, Window: dsp.WindowHann, SampleRate: 2048000, FPS: 20})
	a, _ := NewAverager(AverageConfig{Mode: AverageExponential, Count: 8, TauMs: 500}, 4096)
	out := make([]uint8, 4096)
	red := make([]uint8, 1000)
	x := toneAt(262144, 0.1, 0.5)
	fn := func(f *Frame) {
		if db, _, ok := a.Push(f.Power, 0.05); ok {
			Quantize(out, db)
			ReduceMax(red, out)
		}
	}
	if n := testing.AllocsPerRun(5, func() { e.Process(x, fn) }); n != 0 {
		t.Fatalf("allocs=%v", n)
	}
}
