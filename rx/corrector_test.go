package rx

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/dsp"
)

const (
	testRate = 1_000_000
	testLen  = 16384
	toneBin  = 0.125 // cycles per sample: an exact number of cycles in a block
)

// block builds a tone of amplitude 0.25 on an offset of (0.2, -0.1).
func block(p *driver.Pool, f driver.Format, offI, offQ float64) *driver.Block {
	b := p.Get()
	b.Format, b.Rate, b.Center, b.Seq = f, testRate, 100_000_000, 7
	b.Samples = b.Samples[:testLen*f.BytesPerSample()]
	for k := range testLen {
		s, c := math.Sincos(2 * math.Pi * toneBin * float64(k))
		i, q := 0.25*c+offI, 0.25*s+offQ
		switch f {
		case driver.FormatCU8:
			b.Samples[2*k], b.Samples[2*k+1] = byte(math.Round((i+1)*127.5)), byte(math.Round((q+1)*127.5))
		case driver.FormatCS16:
			binary.LittleEndian.PutUint16(b.Samples[4*k:], uint16(int16(math.Round(i*32768))))
			binary.LittleEndian.PutUint16(b.Samples[4*k+2:], uint16(int16(math.Round(q*32768))))
		case driver.FormatCF32:
			binary.LittleEndian.PutUint32(b.Samples[8*k:], math.Float32bits(float32(i)))
			binary.LittleEndian.PutUint32(b.Samples[8*k+4:], math.Float32bits(float32(q)))
		}
	}
	return b
}

// measure returns the offset and the amplitude of the tone.
func measure(t *testing.T, b *driver.Block) (dc, tone float64) {
	t.Helper()
	x := make([]complex64, b.Len())
	if dsp.Convert(x, b.Format, b.Samples) != len(x) {
		t.Fatal("unreadable block")
	}
	var mean, at complex128
	for k, v := range x {
		s, c := math.Sincos(2 * math.Pi * toneBin * float64(k))
		mean += complex128(v)
		at += complex128(v) * complex(c, -s)
	}
	n := complex(float64(len(x)), 0)
	return math.Hypot(real(mean/n), imag(mean/n)), math.Hypot(real(at/n), imag(at/n))
}

func TestRemovesDCInEveryFormat(t *testing.T) {
	for _, f := range []driver.Format{driver.FormatCU8, driver.FormatCS16, driver.FormatCF32} {
		for _, m := range []Mode{DCOnly, DCAndIQ} {
			p := driver.NewPool(testLen * f.BytesPerSample())
			out := NewCorrector(m).Process(block(p, f, 0.2, -0.1))
			if out.Format != driver.FormatCF32 || out.Len() != testLen || out.Seq != 7 || out.Rate != testRate {
				t.Fatalf("%v mode %d: %v of %d samples, seq %d", f, m, out.Format, out.Len(), out.Seq)
			}
			dc, tone := measure(t, out)
			if dc > 1e-3 || math.Abs(tone-0.25) > 5e-3 {
				t.Errorf("%v mode %d: offset %.5f, tone %.4f", f, m, dc, tone)
			}
			out.Release()
		}
	}
}

func TestFollowsARetune(t *testing.T) {
	p := driver.NewPool(testLen * 8)
	c := NewCorrector(DCOnly)
	c.Process(block(p, driver.FormatCF32, 0.2, -0.1)).Release()
	b := block(p, driver.FormatCF32, -0.3, 0.3)
	b.Center, b.Retuned = 101_000_000, true
	out := c.Process(b)
	if dc, _ := measure(t, out); dc > 1e-3 || !out.Retuned {
		t.Errorf("offset %.5f after the retune", dc)
	}
}

func TestOffPassesThrough(t *testing.T) {
	p := driver.NewPool(testLen * 2)
	c := NewCorrector(Off)
	b := block(p, driver.FormatCU8, 0.2, -0.1)
	if c.Process(b) != b {
		t.Fatal("Off replaced the block")
	}
	c.SetMode(DCOnly)
	out := c.Process(b)
	if dc, _ := measure(t, out); dc > 1e-3 {
		t.Errorf("offset %.5f after switching on", dc)
	}
}

type keep struct{ got *driver.Block }

func (k *keep) Push(b *driver.Block) { k.got = b }

func TestSink(t *testing.T) {
	p := driver.NewPool(testLen * 2)
	var k keep
	Sink(&k, NewCorrector(DCOnly)).Push(block(p, driver.FormatCU8, 0.2, -0.1))
	if k.got == nil || k.got.Format != driver.FormatCF32 {
		t.Fatal("no corrected block")
	}
}

func TestProcessDoesNotAllocate(t *testing.T) {
	in := driver.NewPool(testLen * 2)
	c := NewCorrector(DCAndIQ)
	c.Process(block(in, driver.FormatCU8, 0.1, 0.1)).Release()
	n := testing.AllocsPerRun(100, func() {
		b := in.Get()
		b.Format, b.Rate = driver.FormatCU8, testRate
		c.Process(b).Release()
	})
	if n >= 1 { // sync.Pool may refill after a collection
		t.Errorf("%.1f allocations per block", n)
	}
}

func TestSettingDescribesAndSets(t *testing.T) {
	c := NewCorrector(Off)
	for _, o := range c.Setting().Options {
		if err := c.Set(o.Value); err != nil || c.Setting().Value != o.Value {
			t.Errorf("%s: %v", o.Value, err)
		}
	}
	if c.Set("x") == nil {
		t.Error("unknown mode accepted")
	}
}
