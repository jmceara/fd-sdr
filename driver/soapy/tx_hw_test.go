//go:build hw

package soapy

// Hardware test of the transmit path: a LimeSDR (or another radio that transmits) sends a tone and an
// RTL-SDR in direct-sampling mode (HF) hears it. Opt-in, because it radiates:
//
//	FD_HW_TX=1 go test -tags hw -run HW_TxToneHeardByRTL -v ./driver/soapy/
//
// Variables: FD_SOAPY_LIB (library folder), FD_TX_ARGS (default driver=lime), FD_RX_ARGS (default
// driver=rtlsdr), FD_TX_FREQ (Hz, default 433920000, ISM; below 24 MHz the RTL uses direct sampling), FD_TX_GAIN (dB, default 45), FD_TX_ANTENNA (default BAND1).
// The operator is responsible for transmitting within the rules of the licence and band plan.

import (
	"context"
	"math"
	"os"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/txguard"
	"github.com/jmceara/fd-sdr/dsp"
	"github.com/jmceara/fd-sdr/dsp/fft"
	"github.com/jmceara/fd-sdr/txkit"
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

type iqSink struct {
	mu  sync.Mutex
	buf []complex64
}

func (s *iqSink) Push(b *driver.Block) {
	tmp := make([]complex64, len(b.Samples)/b.Format.BytesPerSample())
	n := dsp.Convert(tmp, b.Format, b.Samples)
	s.mu.Lock()
	s.buf = append(s.buf, tmp[:n]...)
	s.mu.Unlock()
	b.Release()
}

func (s *iqSink) take() []complex64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.buf
	s.buf = nil
	return out
}

// spectrum averages the power spectrum (FFT-shifted: index n/2 is 0 Hz) of x with a Hann window.
func spectrum(t *testing.T, x []complex64, n int) []float64 {
	p, err := fft.NewPlan(n)
	if err != nil {
		t.Fatal(err)
	}
	acc := make([]float64, n)
	in, out := make([]complex64, n), make([]complex64, n)
	segs := 0
	for off := 0; off+n <= len(x); off += n {
		var mean complex64
		for i := 0; i < n; i++ {
			mean += x[off+i]
		}
		mean /= complex(float32(n), 0)
		for i := 0; i < n; i++ {
			w := float32(0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n)))
			in[i] = (x[off+i] - mean) * complex(w, 0)
		}
		p.Forward(out, in)
		for i := 0; i < n; i++ {
			k := (i + n/2) % n
			acc[k] += float64(real(out[i]))*float64(real(out[i])) + float64(imag(out[i]))*float64(imag(out[i]))
		}
		segs++
	}
	if segs == 0 {
		t.Fatal("not enough samples")
	}
	for i := range acc {
		acc[i] /= float64(segs)
	}
	return acc
}

func median(v []float64) float64 {
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	return c[len(c)/2]
}

func TestHW_TxToneHeardByRTL(t *testing.T) {
	if os.Getenv("FD_HW_TX") != "1" {
		t.Skip("set FD_HW_TX=1: this test transmits")
	}
	lib := os.Getenv("FD_SOAPY_LIB")
	freq, _ := strconv.ParseInt(envOr("FD_TX_FREQ", "433920000"), 10, 64)
	gain, _ := strconv.ParseFloat(envOr("FD_TX_GAIN", "45"), 64)
	txRate := 4000000
	const rxRate, offset = 2048000, 10000.0

	rx, err := Open(Options{LibPath: lib, Args: envOr("FD_RX_ARGS", "driver=rtlsdr"), Rate: rxRate})
	if err != nil {
		t.Fatal(err)
	}
	// Not closed on purpose: with the PothosSDR 2021 modules on Windows, SoapySDRDevice_unmake of the RTL-SDR crashes
	// (access violation inside the module) once a LimeSDR has been made in the same process. The process ends right after.
	if freq < 24_000_000 { // HF: through the Q branch (the tuner stops at 24 MHz)
		if err := rx.WriteSetting("direct_samp", "2"); err != nil {
			t.Fatal(err)
		}
	}
	if err := rx.SetCenter(freq); err != nil {
		t.Fatal(err)
	}
	if err := rx.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 30}); err != nil {
		t.Fatal(err)
	}
	sink := &iqSink{}
	if err := rx.Start(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	sink.take()
	time.Sleep(1500 * time.Millisecond)
	base := spectrum(t, sink.take(), 8192)

	lime, err := Open(Options{LibPath: lib, Args: envOr("FD_TX_ARGS", "driver=lime"), Rate: txRate})
	if err != nil {
		t.Fatal(err)
	}
	defer lime.Close()
	g := txguard.New(lime, txguard.Policy{Enabled: true, Bands: []txguard.Band{{MinHz: freq - 100000, MaxHz: freq + 100000}},
		OccupiedHz: 2*int64(offset) + 2000, MaxGainDB: gain, MaxAmplitude: 0.5, MaxDuration: 10 * time.Second})
	for _, err := range []error{g.SetTxRate(txRate), g.SetTxAntenna(envOr("FD_TX_ANTENNA", "BAND1")), g.SetTxCenter(freq), g.SetTxGain(gain)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	tone := &txkit.Tone{OffsetHz: offset, Amp: 0.5, Rate: txRate, Duration: 4 * time.Second}
	sink.take()
	if err := g.StartTx(context.Background(), tone); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond) // let the radio settle
	sink.take()
	time.Sleep(1500 * time.Millisecond)
	during := spectrum(t, sink.take(), 8192)
	if err := g.StopTx(); err != nil {
		t.Fatal(err)
	}
	t.Logf("tx stats %+v err %v", g.TxStats(), g.TxErr())

	// Strongest bin within 2..40 kHz of the centre (either side: the Q branch may mirror) against the noise before.
	bin := float64(rxRate) / 8192
	best, bestHz := 0.0, 0.0
	for i, p := range during {
		hz := (float64(i) - 4096) * bin
		if math.Abs(hz) < 2000 || math.Abs(hz) > 40000 {
			continue
		}
		if p > best {
			best, bestHz = p, hz
		}
	}
	noise := median(base)
	snr := 10 * math.Log10(best/noise)
	t.Logf("peak %.0f Hz, %.1f dB above the noise floor before transmitting (offset sent: +%.0f Hz)", bestHz, snr, offset)
	if snr < 10 || math.Abs(math.Abs(bestHz)-offset) > 300 {
		t.Fatalf("the tone was not heard: peak %.0f Hz at %.1f dB", bestHz, snr)
	}
}

// decodeCW turns an envelope (one value per `step` samples at `rate`) into text, given the dot length in seconds.
func decodeCW(env []float64, rate float64, step int, dot float64) string {
	lo, hi := env[0], env[0]
	for _, v := range env {
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	thr := (lo + hi) / 2
	un := dot * rate / float64(step) // samples of env per dot
	rev := map[string]rune{}
	for r := rune(0); r < 128; r++ {
		if c := txkit.Morse(r); c != "" {
			rev[c] = r
		}
	}
	var out []rune
	cur := ""
	state, n := false, 0
	var dbg []string
	defer func() { println("runs(dots):", join(dbg), "thr", thr, "lo", lo, "hi", hi) }()
	flush := func(on bool, n int) {
		u := float64(n) / un
		if on {
			dbg = append(dbg, "+"+strconv.FormatFloat(u, 'f', 1, 64))
		} else {
			dbg = append(dbg, "-"+strconv.FormatFloat(u, 'f', 1, 64))
		}
		switch {
		case on && u > 2:
			cur += "-"
		case on:
			cur += "."
		case u > 5: // word gap
			if cur != "" {
				out = append(out, rev[cur])
				cur = ""
			}
			out = append(out, ' ')
		case u > 2: // letter gap
			if cur != "" {
				out = append(out, rev[cur])
				cur = ""
			}
		}
	}
	started := false
	for _, v := range env {
		on := v > thr
		if !started {
			if !on {
				continue
			}
			started, state, n = true, true, 0
		}
		if on == state {
			n++
			continue
		}
		flush(state, n)
		state, n = on, 1
	}
	if state {
		flush(true, n)
	}
	if cur != "" {
		out = append(out, rev[cur])
	}
	return string(out)
}

func TestHW_CWHeardAndDecoded(t *testing.T) {
	if os.Getenv("FD_HW_TX") != "1" {
		t.Skip("set FD_HW_TX=1: this test transmits")
	}
	lib := os.Getenv("FD_SOAPY_LIB")
	freq, _ := strconv.ParseInt(envOr("FD_TX_FREQ", "433920000"), 10, 64)
	gain, _ := strconv.ParseFloat(envOr("FD_TX_GAIN", "45"), 64)
	text := envOr("FD_TX_TEXT", "CQ TEST")
	txRate, rxRate, offset, wpm := 4000000, 2048000, 10000.0, 15.0

	rx, err := Open(Options{LibPath: lib, Args: envOr("FD_RX_ARGS", "driver=rtlsdr"), Rate: rxRate})
	if err != nil {
		t.Fatal(err)
	}
	// Not closed on purpose: with the PothosSDR 2021 modules on Windows, SoapySDRDevice_unmake of the RTL-SDR crashes
	// (access violation inside the module) once a LimeSDR has been made in the same process. The process ends right after.
	if freq < 24_000_000 {
		_ = rx.WriteSetting("direct_samp", "2")
	}
	if err := rx.SetCenter(freq); err != nil {
		t.Fatal(err)
	}
	_ = rx.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 30})
	sink := &iqSink{}
	if err := rx.Start(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	lime, err := Open(Options{LibPath: lib, Args: envOr("FD_TX_ARGS", "driver=lime"), Rate: txRate})
	if err != nil {
		t.Fatal(err)
	}
	defer lime.Close()
	g := txguard.New(lime, txguard.Policy{Enabled: true, Bands: []txguard.Band{{MinHz: freq - 100000, MaxHz: freq + 100000}},
		OccupiedHz: 2*int64(offset) + 2000, MaxGainDB: gain, MaxAmplitude: 0.5, MaxDuration: 60 * time.Second})
	for _, err := range []error{g.SetTxRate(txRate), g.SetTxAntenna(envOr("FD_TX_ANTENNA", "BAND1")), g.SetTxCenter(freq), g.SetTxGain(gain)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	cw, err := txkit.NewCW(txkit.CWConfig{Text: text, WPM: wpm, OffsetHz: offset, Amp: 0.5, Rate: txRate,
		LeadIn: 300 * time.Millisecond, LeadOut: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	sink.take()
	if err := g.StartTx(context.Background(), cw); err != nil {
		t.Fatal(err)
	}
	<-g.TxDone()
	t.Logf("tx stats %+v err %v", g.TxStats(), g.TxErr())
	time.Sleep(1500 * time.Millisecond) // the radio and the receiver still hold the last samples
	_ = g.StopTx()
	x := sink.take()

	// Mix the tone to DC and average 1 ms: the keyed envelope.
	step := rxRate / 1000
	var env []float64
	for off := 0; off+step <= len(x); off += step {
		var sum complex128
		for i := 0; i < step; i++ {
			ph := -2 * math.Pi * offset * float64(off+i) / float64(rxRate)
			sum += complex128(x[off+i]) * complex(math.Cos(ph), math.Sin(ph))
		}
		env = append(env, math.Hypot(real(sum), imag(sum))/float64(step))
	}
	for i := 0; i+500 <= len(env); i += 500 { // power of the tone every half second
		var m float64
		for _, v := range env[i : i+500] {
			m = math.Max(m, v)
		}
		t.Logf("t=%.1fs peak %.4f", float64(i)/1000, m)
	}
	got := decodeCW(env, float64(rxRate), step, 1.2/wpm)
	t.Logf("sent %q, decoded %q (%d envelope points)", text, got, len(env))
	if got != text {
		t.Fatalf("decoded %q, want %q", got, text)
	}
}

func join(v []string) string {
	o := ""
	for _, s := range v {
		o += s + " "
	}
	return o
}

// TestHW_DescribeRadio prints everything the radio offers through driver.Configurable (FD_SOAPY_ARGS selects it).
func TestHW_DescribeRadio(t *testing.T) {
	d, err := Open(Options{LibPath: os.Getenv("FD_SOAPY_LIB"), Args: envOr("FD_SOAPY_ARGS", "driver=lime")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, tx := range []bool{false, true} {
		ge, err := d.GainElements(tx)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range ge {
			t.Logf("gain tx=%v %-4s %.1f..%.1f step %.1f now %.1f", tx, g.Name, g.Min, g.Max, g.Step, g.Value)
		}
		t.Logf("antennas tx=%v %v  bandwidth %+v", tx, d.AntennaPorts(tx), d.BandwidthRanges(tx))
	}
	st, err := d.Settings()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range st {
		t.Logf("setting %s (%s) kind %d = %q range %v %.1f..%.1f options %v", s.Key, s.Name, s.Kind, s.Value, s.HasRange, s.Min, s.Max, s.Options)
	}
}
