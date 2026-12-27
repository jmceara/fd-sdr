package dsp

import (
	"math"
	"math/cmplx"
	"testing"
)

// impaired returns n samples of a tone of amplitude amp at f (cycles/sample)
// through a front end with Q/I gain ratio gain, phase error phi (radians) and
// DC offset (dcI, dcQ), starting at sample k0.
func impaired(n, k0 int, f, amp, gain, phi, dcI, dcQ float64) []complex64 {
	x := make([]complex64, n)
	for k := range x {
		th := 2 * math.Pi * f * float64(k0+k)
		x[k] = complex(float32(amp*math.Cos(th)+dcI), float32(gain*amp*math.Sin(th+phi)+dcQ))
	}
	return x
}

func TestIQCorrector_RemovesDCAndImage(t *testing.T) {
	const fs, block, f, amp = 2.048e6, 16384, 0.0731, 0.5
	const gain, phi, dcI, dcQ = 1.05, 3 * math.Pi / 180, 0.02, -0.015
	c, err := NewIQCorrector(fs, 0.05, 0.2)
	if err != nil {
		t.Fatal(err)
	}
	// Before: the impairments are visible.
	raw := impaired(block*4, 0, f, amp, gain, phi, dcI, dcQ)
	if s, im := db(toneAmp(raw, 0)/amp), db(toneAmp(raw, -f)/amp); s > -20 || im > -20 {
		t.Fatalf("test signal too clean: spur %.1f image %.1f dBc", s, im)
	}
	var tail []complex64
	total := int(2 * fs)
	for k0 := 0; k0 < total; k0 += block {
		x := impaired(block, k0, f, amp, gain, phi, dcI, dcQ)
		c.Process(x, x)
		if k0+block >= total-block*4 {
			tail = append(tail, x...)
		}
	}
	spur, image := db(toneAmp(tail, 0)/amp), db(toneAmp(tail, -f)/amp)
	if spur > -60 || image > -60 {
		t.Fatalf("after convergence: centre spur %.1f dBc, image %.1f dBc (want < −60)", spur, image)
	}
	if a := toneAmp(tail, f); math.Abs(a-amp) > 0.01 {
		t.Fatalf("tone amplitude %g", a)
	}
	if i, q := c.DC(); math.Abs(i-dcI) > 1e-4 || math.Abs(q-dcQ) > 1e-4 {
		t.Fatalf("DC estimate %g %g", i, q)
	}
	if g, p := c.Imbalance(); math.Abs(g-gain) > 1e-3 || math.Abs(p-3) > 0.05 {
		t.Fatalf("imbalance estimate gain %g phase %g°", g, p)
	}
	t.Logf("centre spur %.1f dBc, image %.1f dBc", spur, image)
}

func TestIQCorrector_DisabledMeasuresOnly(t *testing.T) {
	c, _ := NewIQCorrector(2.048e6, 0.01, 0.05)
	c.SetEnabled(false)
	x := impaired(65536, 0, 0.1, 0.5, 1.05, 0.05, 0.02, -0.01)
	y := make([]complex64, len(x))
	for range 10 {
		c.Process(y, x)
	}
	if maxAbsDiff(x, y) != 0 {
		t.Fatal("disabled corrector changed the samples")
	}
	if i, _ := c.DC(); math.Abs(i-0.02) > 1e-3 {
		t.Fatalf("disabled corrector does not measure: DC %g", i)
	}
	c.SetEnabled(true)
	c.Process(y, x)
	if db(toneAmp(y, 0)/0.5) > -50 {
		t.Fatal("re-enabled corrector does not correct")
	}
}

func TestIQCorrector_SilenceAndRetune(t *testing.T) {
	c, _ := NewIQCorrector(2.048e6, 0.01, 0.05)
	z := make([]complex64, 4096)
	c.Process(z, z)
	for _, v := range z {
		if v != 0 {
			t.Fatal("silence not passed through")
		}
	}
	x := impaired(16384, 0, 0.1, 0.5, 1, 0, 0.1, 0.1)
	c.Process(x, x)
	c.RetuneDC()
	x = impaired(16384, 0, 0.1, 0.5, 1, 0, -0.05, 0.03)
	c.Process(x, x)
	if i, q := c.DC(); math.Abs(i+0.05) > 1e-3 || math.Abs(q-0.03) > 1e-3 {
		t.Fatalf("DC not re-seeded after retune: %g %g", i, q)
	}
	c.Reset()
	if i, q := c.DC(); i != 0 || q != 0 {
		t.Fatal("reset")
	}
	if _, err := NewIQCorrector(2.048e6, 0, 0.1); err == nil {
		t.Fatal("zero time constant accepted")
	}
	if _, err := NewIQCorrector(0, 0.1, 0.1); err == nil {
		t.Fatal("zero rate accepted")
	}
}

func TestIQCorrector_ZeroAllocs(t *testing.T) {
	c, _ := NewIQCorrector(2.048e6, 0.05, 0.5)
	x := noise(16384, 7)
	if a := testing.AllocsPerRun(10, func() { c.Process(x, x) }); a != 0 {
		t.Fatalf("allocs=%v", a)
	}
}

// BenchmarkIQCorrector: one 16 384-sample block (8 ms at 2.048 MS/s).
func BenchmarkIQCorrector(b *testing.B) {
	c, _ := NewIQCorrector(2.048e6, 0.05, 0.5)
	x := noise(16384, 8)
	c.Process(x, x)
	b.SetBytes(int64(len(x)) * 8)
	b.ResetTimer()
	for b.Loop() {
		c.Process(x, x)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(len(x)), "ns/sample")
}

// quantizeCU8 turns samples into offset-binary bytes, as an RTL-SDR sends them.
func quantizeCU8(x []complex64) []byte {
	b := make([]byte, 2*len(x))
	q := func(v float32) byte { return byte(math.Max(0, math.Min(255, math.Round((float64(v)+1)*127.5)))) }
	for i, v := range x {
		b[2*i], b[2*i+1] = q(real(v)), q(imag(v))
	}
	return b
}

// The fused path (conversion and correction in one pass) follows the
// two-step one: same estimates, same samples within float32 rounding, and the
// same image rejection.
func TestIQCorrector_ProcessCU8MatchesTwoSteps(t *testing.T) {
	const fs, block, f, amp = 2.048e6, 2048, 0.0731, 0.5
	a, _ := NewIQCorrector(fs, 0.05, 0.2)
	b, _ := NewIQCorrector(fs, 0.05, 0.2)
	xa, xb := make([]complex64, block), make([]complex64, block)
	var tail []complex64
	total := int(fs)
	for k0 := 0; k0 < total; k0 += block {
		raw := quantizeCU8(impaired(block, k0, f, amp, 1.05, 3*math.Pi/180, 0.02, -0.015))
		ConvertCU8(xa, raw)
		a.Process(xa, xa)
		if n := b.ProcessCU8(xb, raw); n != block {
			t.Fatalf("ProcessCU8 wrote %d", n)
		}
		for i := range xa {
			if d := cmplxAbs(xa[i] - xb[i]); d > 2e-5 {
				t.Fatalf("k0=%d i=%d: fused %v, two steps %v", k0, i, xb[i], xa[i])
			}
		}
		if k0+block >= total-block*16 {
			tail = append(tail, xb...)
		}
	}
	ai, aq := a.DC()
	bi, bq := b.DC()
	ag, ap := a.Imbalance()
	bg, bp := b.Imbalance()
	if math.Abs(ai-bi) > 1e-6 || math.Abs(aq-bq) > 1e-6 || math.Abs(ag-bg) > 1e-5 || math.Abs(ap-bp) > 1e-3 {
		t.Fatalf("estimates: fused DC %g %g imb %g %g°, two steps DC %g %g imb %g %g°", bi, bq, bg, bp, ai, aq, ag, ap)
	}
	if image := db(toneAmp(tail, -f) / amp); image > -55 {
		t.Fatalf("fused image %.1f dBc", image)
	}
	// Disabled: exactly the plain conversion.
	b.SetEnabled(false)
	raw := quantizeCU8(impaired(block, 0, f, amp, 1.05, 0.05, 0.02, -0.015))
	ConvertCU8(xa, raw)
	b.ProcessCU8(xb, raw)
	for i := range xa {
		if xa[i] != xb[i] {
			t.Fatalf("disabled: sample %d changed", i)
		}
	}
	if allocs := testing.AllocsPerRun(10, func() { a.ProcessCU8(xb, raw) }); allocs != 0 {
		t.Fatalf("ProcessCU8 allocates %v", allocs)
	}
}

func cmplxAbs(x complex64) float64 { return math.Hypot(float64(real(x)), float64(imag(x))) }

func TestIQCorrectorWithoutBalanceOnlyRemovesDC(t *testing.T) {
	c, err := NewIQCorrector(1000, 0.01, 0.01)
	if err != nil {
		t.Fatal(err)
	}
	c.SetBalance(false)
	src := make([]complex64, 1024)
	for k := range src {
		s, co := math.Sincos(2 * math.Pi * float64(k) / 16)
		src[k] = complex(float32(0.5*co+0.1), float32(0.3*s-0.1))
	}
	dst := make([]complex64, len(src))
	c.Process(dst, src)
	c.Process(dst, src)
	for k, x := range dst {
		if d := cmplx.Abs(complex128(x - (src[k] - complex(0.1, -0.1)))); d > 1e-4 {
			t.Fatalf("sample %d differs by %g", k, d)
		}
	}
}
