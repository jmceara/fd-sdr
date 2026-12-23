package adsb_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/adsb"
	"github.com/jmceara/fd-sdr/adsb/adsbtest"
	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/internal/testtmp"
)

func TestAppendBeast(t *testing.T) {
	f := &adsb.Frame{Tick: 0x1A0000001A00 - 768, Len: 7, Signal: 0.25}
	copy(f.Data[:], []byte{0x5D, 0x1A, 1, 2, 3, 4, 5})
	want := []byte{0x1A, '2', 0x1A, 0x1A, 0, 0, 0, 0x1A, 0x1A, 0, 128, 0x5D, 0x1A, 0x1A, 1, 2, 3, 4, 5}
	if got := adsb.AppendBeast(nil, f); !bytes.Equal(got, want) {
		t.Errorf("got  % x\nwant % x", got, want)
	}
	for n, kind := range map[int]byte{2: '1', 7: '2', 14: '3'} {
		if got := adsb.AppendBeast(nil, &adsb.Frame{Len: n}); got[1] != kind || len(got) != 9+n {
			t.Errorf("%d bytes: type %c, %d bytes", n, got[1], len(got))
		}
	}
	// The clock wraps after 48 bits, the level never says "nothing".
	if got := adsb.AppendBeast(nil, &adsb.Frame{Tick: 1<<48 - 768, Len: 7}); !bytes.Equal(got[2:9], []byte{0, 0, 0, 0, 0, 0, 1}) {
		t.Errorf("wrap: % x", got[2:9])
	}
}

func TestAppendAVR(t *testing.T) {
	f := &adsb.Frame{Tick: 0x12345678 - 768, Len: 14}
	copy(f.Data[:], ids)
	if got := string(adsb.AppendAVR(nil, f)); got != "*8D4840D6202CC371C32CE0576098;\n" {
		t.Error(got)
	}
	if got := string(adsb.AppendAVRTime(nil, f)); got != "@0000123456788D4840D6202CC371C32CE0576098;\n" {
		t.Error(got)
	}
}

func TestFilter(t *testing.T) {
	squitter := &adsb.Frame{DF: 17}
	fixed := &adsb.Frame{DF: 17, Fixed: 1}
	altitude := &adsb.Frame{DF: 4, Addr: 0xABCDEF}
	allCall := &adsb.Frame{DF: 11}
	answer := &adsb.Frame{DF: 11, Interrogator: 3}
	for _, c := range []struct {
		filter adsb.Filter
		pass   []*adsb.Frame
	}{
		{adsb.Filter{}, []*adsb.Frame{squitter, fixed, altitude, allCall, answer}},
		{adsb.Filter{TrustedOnly: true}, []*adsb.Frame{squitter, fixed, allCall}},
		{adsb.Filter{SquittersOnly: true}, []*adsb.Frame{squitter, fixed}},
		{adsb.Filter{SquittersOnly: true, NoFixed: true}, []*adsb.Frame{squitter}},
		{adsb.Filter{Addresses: []uint32{0xABCDEF, 0x123456}}, []*adsb.Frame{altitude}},
	} {
		for _, f := range []*adsb.Frame{squitter, fixed, altitude, allCall, answer} {
			if want := slices.Contains(c.pass, f); c.filter.Pass(f) != want {
				t.Errorf("%+v: DF%d fixed %d interrogator %d: want %v", c.filter, f.DF, f.Fixed, f.Interrogator, want)
			}
		}
	}
}

func TestParseAddresses(t *testing.T) {
	got, err := adsb.ParseAddresses(" 4840d6, ABCDEF")
	if err != nil || !slices.Equal(got, []uint32{0x4840D6, 0xABCDEF}) {
		t.Errorf("%x %v", got, err)
	}
	for _, s := range []string{"4840D", "4840D6F", "GGGGGG", "+840D6"} {
		if _, err := adsb.ParseAddresses(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestParseGain(t *testing.T) {
	for s, want := range map[string]adsb.Gain{"": {}, "auto": {}, "max": {Mode: adsb.GainMax},
		"agc": {Mode: adsb.GainAGC}, "40.2": {Mode: adsb.GainFixed, DB: 40.2}} {
		if got, err := adsb.ParseGain(s); err != nil || got != want {
			t.Errorf("%q: %+v %v", s, got, err)
		}
	}
	for _, s := range []string{"loud", "NaN", "1e999"} {
		if _, err := adsb.ParseGain(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestServer_SendsToEveryClient(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := adsb.NewServer(l, adsb.AppendAVR, adsb.Filter{SquittersOnly: true})
	defer s.Close()
	var conns []net.Conn
	for range 2 {
		c, err := net.Dial("tcp", s.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		conns = append(conns, c)
	}
	waitFor(t, func() bool { return s.Clients() == 2 })
	f := &adsb.Frame{DF: 17, Len: 14}
	copy(f.Data[:], ids)
	s.Publish(&adsb.Frame{DF: 4, Len: 7}) // filtered out
	s.Publish(f)
	for _, c := range conns {
		line, err := bufio.NewReader(c).ReadString('\n')
		if err != nil || line != "*8D4840D6202CC371C32CE0576098;\n" {
			t.Errorf("%q %v", line, err)
		}
	}
	conns[0].Close()
	waitFor(t, func() bool { return s.Clients() == 1 })
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	if _, err := conns[1].Read(make([]byte, 1)); !errors.Is(err, io.EOF) && err == nil {
		t.Error("still connected after Close")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !ok() {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("timed out")
		}
	}
}

func TestReceiver_ReplaysARecording(t *testing.T) {
	sig, _ := adsbtest.Traffic{Rate: adsb.Rate24, Seconds: 0.5, PerSec: 400, Aircraft: 5, Noise: noise,
		SNR: [2]float64{20, 30}, Seed: 8}.Build()
	iq := sig.Render()
	path := filepath.Join(testtmp.Dir(t), "traffic.bin")
	if err := os.WriteFile(path, iq, 0o600); err != nil {
		t.Fatal(err)
	}
	want, _ := demodulate(t, adsb.Config{Fix: 1}, iq)
	dev, err := adsb.OpenRecording(path, 0, false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	var got []adsb.Frame
	r, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{Demod: adsb.Config{Fix: 1}, Lossless: true},
		func(f *adsb.Frame) { got = append(got, *f) })
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) || len(got) < 100 {
		t.Errorf("%d frames through the receiver, %d directly", len(got), len(want))
	}
	st := r.Stats()
	if st.Accepted != uint64(len(got)) || st.Samples != uint64(len(iq)/2) || st.Dropped != 0 || st.Gaps != 0 || !math.IsNaN(st.GainDB) {
		t.Errorf("stats %+v", st)
	}
}

// radio is a device driven by the test.
type radio struct {
	driver.Device
	caps driver.Capabilities

	mu     sync.Mutex
	center int64
	rate   int
	gains  []driver.GainSpec
	ppm    int
	bias   int
	sink   driver.Sink
	begun  chan struct{}
	done   chan struct{}
	err    error
}

func newRadio() *radio {
	return &radio{begun: make(chan struct{}), done: make(chan struct{}), caps: driver.Capabilities{
		SampleRates: []int{1_024_000, 2_000_000, 2_400_000}, GainsDB: []float64{0, 20, 40, 49.6}}}
}

func (r *radio) Capabilities() driver.Capabilities { return r.caps }
func (r *radio) SetCenter(hz int64) error          { r.center = hz; return nil }
func (r *radio) SetSampleRate(rate int) error      { r.rate = rate; return nil }
func (r *radio) SetPPM(ppm int) error              { r.ppm = ppm; return nil }
func (r *radio) SetBiasTee(bool) error             { r.bias++; return nil }
func (r *radio) SetGain(g driver.GainSpec) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gains = append(r.gains, g)
	return nil
}
func (r *radio) Start(_ context.Context, s driver.Sink) error {
	r.sink = s
	close(r.begun)
	return nil
}
func (r *radio) Done() <-chan struct{} { return r.done }
func (r *radio) Err() error            { return r.err }

func TestNewReceiver_SetsTheDevice(t *testing.T) {
	for _, c := range []struct {
		gain adsb.Gain
		want driver.GainSpec
	}{
		{adsb.Gain{}, driver.GainSpec{Mode: driver.GainDB, DB: 49.6}},
		{adsb.Gain{Mode: adsb.GainMax}, driver.GainSpec{Mode: driver.GainDB, DB: 49.6}},
		{adsb.Gain{Mode: adsb.GainAGC}, driver.GainSpec{Mode: driver.GainAuto}},
		{adsb.Gain{Mode: adsb.GainFixed, DB: 20}, driver.GainSpec{Mode: driver.GainDB, DB: 20}},
	} {
		dev := newRadio()
		if _, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{Gain: c.gain, PPM: 3}, nil); err != nil {
			t.Fatal(err)
		}
		if dev.center != 1_090_000_000 || dev.rate != 2_400_000 || dev.ppm != 3 || dev.bias != 0 || len(dev.gains) != 1 ||
			dev.gains[0].Mode != c.want.Mode || dev.gains[0].DB != c.want.DB {
			t.Errorf("%+v: %d Hz, %d S/s, %d ppm, %d bias-tee calls, gains %+v", c.gain, dev.center, dev.rate, dev.ppm, dev.bias, dev.gains)
		}
	}
	dev := newRadio()
	dev.caps.SampleRates = []int{3_000_000, 6_000_000}
	if _, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{}, nil); err == nil {
		t.Error("a device without a usable rate was accepted")
	}
	if dev.center != 0 {
		t.Error("the refused device was touched")
	}
}

func block(pool *driver.Pool, seq uint64, iq []byte) *driver.Block {
	b := pool.Get()
	b.Samples = b.Samples[:copy(b.Samples, iq)]
	b.Format, b.Rate, b.Seq = driver.FormatCU8, adsb.Rate24, seq
	b.CaptureNs = 1e18 + int64(seq)*1e7
	return b
}

func TestReceiver_GapsAreMarkedAndDecodedStrongMessagesKeepTheGain(t *testing.T) {
	dev := newRadio()
	var got []adsb.Frame
	r, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{Lossless: true,
		Adaptive: adsb.Adaptive{Range: true, Burst: true}}, func(f *adsb.Frame) { got = append(got, *f) })
	if err != nil {
		t.Fatal(err)
	}
	end := make(chan error, 1)
	go func() { end <- r.Run(t.Context()) }()
	<-dev.begun
	const n = 24000 // 10 ms
	pool := driver.NewPool(2 * n)
	loud := one(adsb.Rate24, 40, ids, ids, ids, ids, ids)[:2*n*9/10] // clips
	loud = append(loud, bytes.Repeat([]byte{128}, 2*n-len(loud))...)
	seq := uint64(0)
	for range 1100 { // 11 s
		dev.sink.Push(block(pool, seq, loud))
		seq++
	}
	seq += 5 // lost
	dev.sink.Push(block(pool, seq, loud))
	dev.err = driver.ErrLost
	close(dev.done)
	if err := <-end; !errors.Is(err, driver.ErrLost) {
		t.Errorf("Run returned %v", err)
	}
	st := r.Stats()
	if st.GainDB != 49.6 || len(dev.gains) != 1 {
		t.Errorf("gain %v, commands %+v", st.GainDB, dev.gains)
	}
	if st.Strong == 0 || st.Lost != 5*n || st.Gaps != 1 {
		t.Errorf("strong %d, lost %d, gaps %d", st.Strong, st.Lost, st.Gaps)
	}
	marked := 0
	for _, f := range got {
		if f.Discontinuity {
			marked++
		}
	}
	if marked != 1 {
		t.Errorf("%d frames marked as after a gap, want 1", marked)
	}
}

// The gain a receiver ends with when its noise follows the gain, and when
// strong pulses that are no message fill the band.
func TestReceiver_AutomaticGain(t *testing.T) {
	const n = 24000 // 10 ms
	noise := map[float64][]byte{}
	bursts := map[float64][]byte{}
	own := map[float64][]byte{} // the noise of the converter
	for _, db := range []float64{0, 20, 40, 49.6} {
		own[db] = adsbtest.Signal{Rate: adsb.Rate24, Seconds: 0.01, Noise: 0.05, Seed: 5}.Render()
	}
	for db, rms := range map[float64]float64{0: 0.004, 20: 0.012, 40: 0.03, 49.6: 0.09} { // −48, −38, −30.5, −21 dBFS
		noise[db] = adsbtest.Signal{Rate: adsb.Rate24, Seconds: 0.01, Noise: rms, Seed: 5}.Render()
		b := bytes.Clone(noise[db])
		if db > 20 { // 200 µs of carrier
			for i := range 480 {
				b[2*(9000+i)], b[2*(9000+i)+1] = byte(255*(i&1)), 128
			}
		}
		bursts[db] = b
	}
	for _, c := range []struct {
		name     string
		adaptive adsb.Adaptive
		iq       map[float64][]byte
		seconds  int
		want     float64
	}{
		{"range", adsb.Adaptive{Range: true}, noise, 30, 40},
		{"range, higher target", adsb.Adaptive{Range: true, RangeTarget: 35}, noise, 40, 20},
		{"range, limits", adsb.Adaptive{Range: true, MaxDB: 30, MinDB: 10}, noise, 30, 20},
		{"range, 10 % of the time", adsb.Adaptive{Range: true, DutyCycle: 10}, noise, 30, 40},
		{"range, noise that does not follow the gain", adsb.Adaptive{Range: true}, own, 60, 49.6},
		{"bursts", adsb.Adaptive{Burst: true}, bursts, 40, 20},
		{"bursts ignored", adsb.Adaptive{Range: true}, bursts, 30, 40},
		{"both", adsb.Adaptive{Range: true, Burst: true}, bursts, 60, 20},
		{"neither", adsb.Adaptive{}, bursts, 20, 49.6},
	} {
		t.Run(c.name, func(t *testing.T) {
			dev := newRadio()
			r, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{Lossless: true, Adaptive: c.adaptive}, func(*adsb.Frame) {})
			if err != nil {
				t.Fatal(err)
			}
			end := make(chan error, 1)
			go func() { end <- r.Run(t.Context()) }()
			<-dev.begun
			pool := driver.NewPool(2 * n)
			for seq := range uint64(100 * c.seconds) {
				dev.mu.Lock()
				gain := dev.gains[len(dev.gains)-1].DB
				dev.mu.Unlock()
				dev.sink.Push(block(pool, seq, c.iq[gain]))
			}
			close(dev.done)
			if err := <-end; err != nil {
				t.Fatal(err)
			}
			if st := r.Stats(); st.GainDB != c.want {
				t.Errorf("gain %v, want %v; commands %+v", st.GainDB, c.want, dev.gains)
			}
		})
	}
}

func TestNewReceiver_RefusesWrongSettings(t *testing.T) {
	for _, cfg := range []adsb.ReceiverConfig{
		{Adaptive: adsb.Adaptive{RangeTarget: 90}},
		{Adaptive: adsb.Adaptive{RangePercentile: 100}},
		{Adaptive: adsb.Adaptive{RangeAlpha: math.NaN()}},
		{Adaptive: adsb.Adaptive{BurstQuietRate: 9, BurstLoudRate: 8}},
		{Adaptive: adsb.Adaptive{MinDB: 30, MaxDB: 20}},
		{Adaptive: adsb.Adaptive{MinDB: 60}},
		{Adaptive: adsb.Adaptive{DutyCycle: 101}},
		{Frequency: 5},
		{DigitalAGC: true}, // the device has none
	} {
		if _, err := adsb.NewReceiver(newRadio(), cfg, nil); err == nil {
			t.Errorf("%+v accepted", cfg)
		}
	}
	dev := newRadio()
	if _, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{Frequency: 1_090_100_000}, nil); err != nil || dev.center != 1_090_100_000 {
		t.Errorf("tuned to %d: %v", dev.center, err)
	}
}

func TestReceiver_DropsInsteadOfBlockingTheDevice(t *testing.T) {
	dev := newRadio()
	r, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pool := driver.NewPool(16)
	for i := range uint64(100) { // nobody runs it
		r.Push(block(pool, i, make([]byte, 16)))
	}
	if st := r.Stats(); st.Dropped != 100-32 {
		t.Errorf("%d dropped", st.Dropped)
	}
}

func TestReceiver_TapSeesEveryBlock(t *testing.T) {
	sig, _ := adsbtest.Traffic{Rate: adsb.Rate24, Seconds: 0.2, PerSec: 100, Aircraft: 3, Noise: 0.01, SNR: [2]float64{25, 32}, Seed: 5}.Build()
	data := sig.Render()
	path := filepath.Join(testtmp.Dir(t), "tap.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	dev, err := adsb.OpenRecording(path, adsb.Rate24, false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	seen := 0
	rx, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{Lossless: true,
		Tap: func(b *driver.Block) { seen += len(b.Samples) }}, func(*adsb.Frame) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := rx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seen != len(data) {
		t.Errorf("the tap saw %d bytes of %d", seen, len(data))
	}
}

func TestReceiver_UpdatesWhileRunning(t *testing.T) {
	sig, _ := adsbtest.Traffic{Rate: adsb.Rate24, Seconds: 0.5, PerSec: 200, Aircraft: 5, Noise: 0.01, SNR: [2]float64{25, 32}, Seed: 7}.Build()
	path := filepath.Join(testtmp.Dir(t), "update.bin")
	if err := os.WriteFile(path, sig.Render(), 0o600); err != nil {
		t.Fatal(err)
	}
	dev, err := adsb.OpenRecording(path, adsb.Rate24, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	var last uint64
	var backwards bool
	heard := make(chan struct{}, 1)
	cfg := adsb.ReceiverConfig{Demod: adsb.Config{Fix: 1}}
	rx, err := adsb.NewReceiver(dev, cfg, func(f *adsb.Frame) {
		backwards = backwards || f.Tick < last
		last = f.Tick
		select {
		case heard <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ran := make(chan error, 1)
	run, stop := context.WithCancel(ctx)
	defer stop()
	go func() { ran <- rx.Run(run) }()
	<-heard
	before := rx.Stats()
	cfg.Demod.Fix = 2
	if err := rx.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	bad := cfg
	bad.Demod.Fix = 7
	if err := rx.Update(ctx, bad); err == nil {
		t.Error("a wrong setting was taken")
	}
	bad = cfg
	bad.Demod.Rate = adsb.Rate20
	if err := rx.Update(ctx, bad); !errors.Is(err, adsb.ErrRestart) {
		t.Errorf("another rate: %v", err)
	}
	<-heard
	<-heard
	stop()
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
	if after := rx.Stats(); after.Accepted < before.Accepted || after.Samples < before.Samples {
		t.Errorf("the counters started again: %d/%d after %d/%d", after.Accepted, after.Samples, before.Accepted, before.Samples)
	}
	if backwards {
		t.Error("a timestamp went back")
	}
	if err := rx.Update(ctx, cfg); !errors.Is(err, adsb.ErrNotRunning) {
		t.Errorf("after Run: %v", err)
	}
}
