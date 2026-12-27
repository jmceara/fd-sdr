package txguard

import (
	"context"
	"errors"
	"io"
	"math"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/fake"
)

const wait = 5 * time.Second

var band40m = Band{MinHz: 7_000_000, MaxHz: 7_200_000}

func okPolicy() Policy {
	return Policy{Enabled: true, Bands: []Band{band40m}, OccupiedHz: 3_000, MaxGainDB: -10, MaxAmplitude: 0.5, MaxDuration: time.Minute}
}

// tone is an endless source of one constant sample.
type tone struct{ v complex64 }

func (t tone) Fill(dst []complex64) (int, error) {
	for i := range dst {
		dst[i] = t.v
	}
	return len(dst), nil
}

// finite supplies n samples of v and then io.EOF.
type finite struct {
	v complex64
	n int
}

func (f *finite) Fill(dst []complex64) (int, error) {
	k := len(dst)
	if k > f.n {
		k = f.n
	}
	for i := 0; i < k; i++ {
		dst[i] = f.v
	}
	f.n -= k
	if f.n == 0 {
		return k, io.EOF
	}
	return k, nil
}

// short returns half a block, forever.
type short struct{}

func (short) Fill(dst []complex64) (int, error) { return len(dst) / 2, nil }

type failing struct{ err error }

func (f failing) Fill([]complex64) (int, error) { return 0, f.err }

func ready(t *testing.T, p Policy) (*Guarded, *fake.Tx) {
	t.Helper()
	tx := fake.NewTx(fake.TxConfig{})
	g := New(tx, p)
	if err := g.SetTxRate(1_000_000); err != nil {
		t.Fatal(err)
	}
	if err := g.SetTxCenter(7_040_000); err != nil {
		t.Fatal(err)
	}
	if err := g.SetTxGain(-20); err != nil {
		t.Fatal(err)
	}
	return g, tx
}

func finished(t *testing.T, g *Guarded) {
	t.Helper()
	select {
	case <-g.TxDone():
	case <-time.After(wait):
		t.Fatal("the transmission did not end")
	}
}

func TestZeroPolicyDeniesEverythingAndTouchesNothing(t *testing.T) {
	tx := fake.NewTx(fake.TxConfig{})
	g := New(tx, Policy{})
	errs := []error{
		g.SetTxCenter(7_040_000), g.SetTxGain(-30), g.SetTxRate(1_000_000), g.SetTxAntenna("TX"),
		g.StartTx(context.Background(), tone{1}),
	}
	for i, err := range errs {
		if !errors.Is(err, driver.ErrTxDenied) {
			t.Errorf("call %d: got %v, want a denial", i, err)
		}
	}
	if tx.Calls() != 0 {
		t.Errorf("the radio saw %d calls", tx.Calls())
	}
}

func TestBandsAndOccupiedWidth(t *testing.T) {
	g := New(fake.NewTx(fake.TxConfig{}), okPolicy())
	cases := []struct {
		hz int64
		ok bool
	}{
		{7_040_000, true},
		{7_001_500, true},  // the lowest centre that keeps 3 kHz inside
		{7_001_499, false}, // half a kilohertz-and-a-bit short
		{7_198_500, true},
		{7_198_501, false},
		{14_074_000, false},
		{0, false},
	}
	for _, c := range cases {
		err := g.SetTxCenter(c.hz)
		if c.ok && err != nil {
			t.Errorf("%d Hz refused: %v", c.hz, err)
		}
		if !c.ok && !errors.Is(err, driver.ErrTxDenied) {
			t.Errorf("%d Hz accepted or wrong error: %v", c.hz, err)
		}
	}
}

func TestNoBandsAllowsNoFrequency(t *testing.T) {
	p := okPolicy()
	p.Bands = nil
	if err := New(fake.NewTx(fake.TxConfig{}), p).SetTxCenter(7_040_000); !errors.Is(err, driver.ErrTxDenied) {
		t.Fatalf("got %v", err)
	}
}

func TestGainCeiling(t *testing.T) {
	tx := fake.NewTx(fake.TxConfig{})
	g := New(tx, okPolicy())
	if err := g.SetTxGain(-10); err != nil {
		t.Fatalf("the ceiling itself must be accepted: %v", err)
	}
	for _, db := range []float64{-9.9, 0, 30, math.NaN(), math.Inf(1)} {
		if err := g.SetTxGain(db); !errors.Is(err, driver.ErrTxDenied) {
			t.Errorf("%v dB accepted: %v", db, err)
		}
	}
	if _, _, gain, _ := tx.Settings(); gain != -10 {
		t.Errorf("a refused gain reached the radio: %v", gain)
	}
}

func TestStartNeedsEverythingSetThroughTheGuard(t *testing.T) {
	g := New(fake.NewTx(fake.TxConfig{}), okPolicy())
	if err := g.StartTx(context.Background(), tone{0.1}); !errors.Is(err, driver.ErrTxDenied) {
		t.Fatalf("no centre: %v", err)
	}
	_ = g.SetTxCenter(7_040_000)
	if err := g.StartTx(context.Background(), tone{0.1}); !errors.Is(err, driver.ErrTxDenied) {
		t.Fatalf("no gain: %v", err)
	}
	_ = g.SetTxGain(-20)
	for name, mut := range map[string]func(*Policy){
		"no amplitude ceiling": func(p *Policy) { p.MaxAmplitude = 0 },
		"amplitude above one":  func(p *Policy) { p.MaxAmplitude = 1.5 },
		"no maximum duration":  func(p *Policy) { p.MaxDuration = 0 },
	} {
		p := okPolicy()
		mut(&p)
		g.SetPolicy(p)
		if err := g.StartTx(context.Background(), tone{0.1}); !errors.Is(err, driver.ErrTxDenied) {
			t.Errorf("%s: %v", name, err)
		}
	}
	g.SetPolicy(okPolicy())
	if err := g.StartTx(context.Background(), nil); !errors.Is(err, driver.ErrTxDenied) {
		t.Errorf("nil source: %v", err)
	}
}

func TestTransmitsWithinThePolicy(t *testing.T) {
	g, tx := ready(t, okPolicy())
	if err := g.StartTx(context.Background(), &finite{v: 0.25, n: 10_000}); err != nil {
		t.Fatal(err)
	}
	finished(t, g)
	if err := g.TxErr(); err != nil {
		t.Fatalf("a clean end reported %v", err)
	}
	center, rate, gain, _ := tx.Settings()
	if center != 7_040_000 || rate != 1_000_000 || gain != -20 {
		t.Errorf("the radio got %d Hz %d S/s %v dB", center, rate, gain)
	}
	if s := g.TxStats(); s.Samples != 10_000 || s.Clamped != 0 {
		t.Errorf("stats %+v", s)
	}
	if got := len(tx.Recorded()); got != 10_000 {
		t.Errorf("recorded %d samples", got)
	}
}

func TestAmplitudeIsClampedAndBadSamplesBecomeSilence(t *testing.T) {
	g, tx := ready(t, okPolicy())
	nan := float32(math.NaN())
	src := &finite{v: complex(2, 0), n: 4096}
	if err := g.StartTx(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	finished(t, g)
	for i, s := range tx.Recorded() {
		if m := math.Hypot(float64(real(s)), float64(imag(s))); m > 0.5+1e-6 {
			t.Fatalf("sample %d has magnitude %v above the ceiling 0.5", i, m)
		}
	}
	if c := g.TxStats().Clamped; c != 4096 {
		t.Errorf("clamped %d, want 4096", c)
	}
	g2, tx2 := ready(t, okPolicy())
	if err := g2.StartTx(context.Background(), &finite{v: complex(nan, 0), n: 100}); err != nil {
		t.Fatal(err)
	}
	finished(t, g2)
	for _, s := range tx2.Recorded() {
		if s != 0 {
			t.Fatalf("a NaN sample reached the radio as %v", s)
		}
	}
}

func TestDryRunNeverTouchesTheRadio(t *testing.T) {
	p := okPolicy()
	p.DryRun = true
	p.MaxDuration = 2 * time.Second
	g, tx := ready(t, p)
	if err := g.StartTx(context.Background(), tone{0.9}); err != nil {
		t.Fatal(err)
	}
	finished(t, g) // an endless source is cut at MaxDuration worth of samples
	if tx.Calls() != 0 {
		t.Errorf("the radio saw %d calls in a dry run", tx.Calls())
	}
	s := g.TxStats()
	if s.Samples < 2_000_000 || s.Samples > 2_000_000+4096 {
		t.Errorf("a dry run of 2 s at 1 MS/s consumed %d samples", s.Samples)
	}
	if s.Clamped == 0 {
		t.Error("the dry run did not apply the amplitude ceiling")
	}
}

func TestDryRunStillObeysThePolicy(t *testing.T) {
	p := okPolicy()
	p.DryRun = true
	tx := fake.NewTx(fake.TxConfig{})
	g := New(tx, p)
	if err := g.SetTxCenter(14_074_000); !errors.Is(err, driver.ErrTxDenied) {
		t.Errorf("a dry run accepted a frequency outside the bands: %v", err)
	}
	p.Enabled = false
	g.SetPolicy(p)
	if err := g.SetTxCenter(7_040_000); !errors.Is(err, driver.ErrTxDenied) {
		t.Errorf("a dry run ran without consent: %v", err)
	}
}

func TestMaxDurationEndsAnEndlessTransmission(t *testing.T) {
	p := okPolicy()
	p.MaxDuration = 30 * time.Millisecond
	g, _ := ready(t, p)
	if err := g.StartTx(context.Background(), tone{0.1}); err != nil {
		t.Fatal(err)
	}
	finished(t, g)
	if err := g.TxErr(); err != nil {
		t.Errorf("the time limit is not an error: %v", err)
	}
}

func TestRevokingConsentStopsAtOnce(t *testing.T) {
	g, tx := ready(t, okPolicy())
	if err := g.StartTx(context.Background(), tone{0.1}); err != nil {
		t.Fatal(err)
	}
	p := okPolicy()
	p.Enabled = false
	g.SetPolicy(p)
	finished(t, g)
	select {
	case <-tx.TxDone():
	default:
		t.Fatal("the radio is still transmitting after consent was revoked")
	}
	if err := g.StartTx(context.Background(), tone{0.1}); !errors.Is(err, driver.ErrTxDenied) {
		t.Errorf("restarted without consent: %v", err)
	}
}

func TestOneTransmissionAtATimeAndRetuneIsRefused(t *testing.T) {
	g, _ := ready(t, okPolicy())
	if err := g.StartTx(context.Background(), tone{0.1}); err != nil {
		t.Fatal(err)
	}
	if err := g.StartTx(context.Background(), tone{0.1}); !errors.Is(err, driver.ErrBusy) {
		t.Errorf("second start: %v", err)
	}
	if err := g.SetTxCenter(7_050_000); !errors.Is(err, driver.ErrBusy) {
		t.Errorf("retune while transmitting: %v", err)
	}
	if err := g.StopTx(); err != nil {
		t.Fatal(err)
	}
	finished(t, g)
	if err := g.StartTx(context.Background(), &finite{v: 0.1, n: 10}); err != nil {
		t.Errorf("a new transmission after a stop: %v", err)
	}
	finished(t, g)
}

func TestStartAfterANaturalEnd(t *testing.T) {
	g, _ := ready(t, okPolicy())
	for i := 0; i < 2; i++ {
		if err := g.StartTx(context.Background(), &finite{v: 0.1, n: 100}); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		finished(t, g)
	}
}

func TestUnderflowAndSourceErrorAreReported(t *testing.T) {
	g, _ := ready(t, okPolicy())
	if err := g.StartTx(context.Background(), short{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(wait)
	for g.TxStats().Underflows == 0 {
		select {
		case <-deadline:
			t.Fatal("no underflow counted")
		default:
		}
	}
	if err := g.StopTx(); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	if err := g.StartTx(context.Background(), failing{boom}); err != nil {
		t.Fatal(err)
	}
	finished(t, g)
	if err := g.TxErr(); !errors.Is(err, boom) {
		t.Errorf("TxErr = %v", err)
	}
}

func TestStopWithNothingRunning(t *testing.T) {
	if err := New(fake.NewTx(fake.TxConfig{}), okPolicy()).StopTx(); err != nil {
		t.Fatal(err)
	}
}
