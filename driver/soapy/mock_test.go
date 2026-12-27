package soapy

import (
	"context"
	"errors"
	"fmt"
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/native"
)

type mockLib struct {
	mu       sync.Mutex
	calls    []string
	devices  []map[string]string
	makeErr  string
	unmakes  int
	reads    []int32 // results of successive reads (after them: timeouts)
	readPos  int
	noCorr   bool
	setupErr string
	settings map[string]string // module settings readSetting knows (nil = none)

	noTx, fullDuplex bool
	txSetupErr       string
	writeFail        int32
	written          []complex64
	endBursts        int
}

func newMock() *mockLib {
	return &mockLib{devices: []map[string]string{
		{"driver": "rtlsdr", "label": "Generic RTL2832U :: 00000001", "serial": "00000001", "tuner": "Rafael Micro R820T"},
	}, settings: map[string]string{"biastee": "false"}}
}

func (m *mockLib) rec(f string, a ...any) {
	m.mu.Lock()
	m.calls = append(m.calls, fmt.Sprintf(f, a...))
	m.mu.Unlock()
}

func (m *mockLib) log() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

func (m *mockLib) reset() { m.mu.Lock(); m.calls = nil; m.mu.Unlock() }

func (m *mockLib) enumerate(args string) []map[string]string {
	m.rec("enumerate %s", args)
	var out []map[string]string
	for _, d := range m.devices {
		ok := true
		for _, kv := range strings.Split(args, ",") {
			if k, v, found := strings.Cut(kv, "="); found && d[k] != v {
				ok = false
			}
		}
		if ok {
			out = append(out, d)
		}
	}
	return out
}
func (m *mockLib) make(args string) (handle, string) {
	m.rec("make %s", args)
	if m.makeErr != "" {
		return 0, m.makeErr
	}
	return 9, ""
}
func (m *mockLib) unmake(handle) { m.rec("unmake"); m.mu.Lock(); m.unmakes++; m.mu.Unlock() }
func (m *mockLib) sampleRates(handle) []float64 {
	m.rec("rates")
	return []float64{2400000, 250000, 2048000}
}
func (m *mockLib) freqRange(handle) (float64, float64) { m.rec("range"); return 24e6, 1766e6 }
func (m *mockLib) gainNames(handle) []string           { m.rec("gains"); return []string{"TUNER"} }
func (m *mockLib) setSampleRate(_ handle, r float64) int32 {
	m.rec("rate %.0f", r)
	return 0
}
func (m *mockLib) setFrequency(_ handle, hz float64) int32 { m.rec("freq %.0f", hz); return 0 }
func (m *mockLib) setGainMode(_ handle, a bool) int32      { m.rec("gainmode %v", a); return 0 }
func (m *mockLib) setGain(_ handle, db float64) int32      { m.rec("gain %.1f", db); return 0 }
func (m *mockLib) setGainElement(_ handle, n string, db float64) int32 {
	m.rec("element %s %.1f", n, db)
	return 0
}
func (m *mockLib) setFreqCorrection(_ handle, p float64) int32 {
	if m.noCorr {
		return errNotSupp
	}
	m.rec("ppm %.0f", p)
	return 0
}
func (m *mockLib) writeSetting(_ handle, k, v string) int32 {
	m.rec("setting %s=%s", k, v)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.settings[k]; ok {
		m.settings[k] = v
	}
	return 0
}
func (m *mockLib) setAntenna(_ handle, n string) int32 {
	m.rec("antenna %s", n)
	if n == "NONE" {
		return errNotSupp
	}
	return 0
}
func (m *mockLib) readSetting(_ handle, k string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings[k]
}
func (m *mockLib) setupStream(_ handle, f string) (uintptr, string) {
	m.rec("setup %s", f)
	if m.setupErr != "" {
		return 0, m.setupErr
	}
	return 77, ""
}
func (m *mockLib) activate(handle, uintptr) int32    { m.rec("activate"); return 0 }
func (m *mockLib) deactivate(handle, uintptr) int32  { m.rec("deactivate"); return 0 }
func (m *mockLib) closeStream(handle, uintptr) int32 { m.rec("closestream"); return 0 }
func (m *mockLib) lastError() string                 { return "mock error" }
func (m *mockLib) newReader(handle, uintptr) reader  { return &mockReader{m: m} }

type mockReader struct{ m *mockLib }

func (r *mockReader) read(buf []byte, bps, _ int) int32 {
	m := r.m
	if m.readPos >= len(m.reads) {
		time.Sleep(time.Millisecond) // a timeout takes time in the real library
		return errTimeout
	}
	n := m.reads[m.readPos]
	m.readPos++
	if n > 0 {
		for i := 0; i < int(n)*bps; i++ {
			buf[i] = byte(m.readPos)
		}
	}
	return n
}

type collect struct {
	mu     sync.Mutex
	blocks []driver.Block
}

func (c *collect) Push(b *driver.Block) {
	c.mu.Lock()
	cp := *b
	cp.Samples = append([]byte(nil), b.Samples...)
	c.blocks = append(c.blocks, cp)
	c.mu.Unlock()
	b.Release()
}

func (c *collect) n() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.blocks) }

type releaseSink struct{}

func (releaseSink) Push(b *driver.Block) { b.Release() }

// oneAtATime fails the test when a second search starts during another.
type oneAtATime struct {
	*mockLib
	t  *testing.T
	in atomic.Int32
}

func (o *oneAtATime) during(f func()) {
	if o.in.Add(1) != 1 {
		o.t.Error("two searches at once")
	}
	runtime.Gosched()
	f()
	o.in.Add(-1)
}

func (o *oneAtATime) enumerate(args string) (r []map[string]string) {
	o.during(func() { r = o.mockLib.enumerate(args) })
	return r
}

func (o *oneAtATime) make(args string) (h handle, msg string) {
	o.during(func() { h, msg = o.mockLib.make(args) })
	return h, msg
}

func TestSearches_OneAtATime_RegressionHashCollision(t *testing.T) {
	l := &oneAtATime{mockLib: newMock(), t: t}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				list(l, "")
				return
			}
			if d, err := openWith(l, Options{}); err != nil {
				t.Error(err)
			} else {
				d.Close()
			}
		}()
	}
	wg.Wait()
}

func TestList_ReopenArgsAndInfo(t *testing.T) {
	m := newMock()
	m.devices = append(m.devices, map[string]string{"driver": "remote", "remote": "tcp://10.0.0.5:55132", "remote:driver": "rtlsdr", "label": "remote"})
	got := list(m, "")
	if len(got) != 2 || got[0].ID != "soapy:driver=rtlsdr,serial=00000001" || got[0].Serial != "00000001" || got[0].Tuner != "Rafael Micro R820T" {
		t.Fatalf("list %+v", got)
	}
	if got[1].ID != "soapy:driver=remote,remote=tcp://10.0.0.5:55132,remote:driver=rtlsdr" {
		t.Fatalf("remote id %q", got[1].ID)
	}
	if reopenArgs(map[string]string{"driver": "audio", "device_id": "3"}) != "device_id=3,driver=audio" {
		t.Fatal("args without serial must keep every key")
	}
}

func TestBiasTee_OffAtOpenReadBackAndUnknownKey(t *testing.T) {
	m := newMock()
	d, err := openWith(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	hasCall(t, m.log(), "setting biastee=false")
	if !d.Capabilities().BiasTee {
		t.Fatal("module knows biastee: switch must be offered")
	}
	for _, on := range []bool{true, false} {
		if err := d.SetBiasTee(on); err != nil {
			t.Fatal(err)
		}
		if got, err := d.BiasTee(); err != nil || got != on {
			t.Fatalf("read back %v, %v; want %v", got, err, on)
		}
	}
	// A module without the setting (readSetting "") gets no write and no switch.
	m2 := newMock()
	m2.settings = nil
	d2, err := openWith(m2, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range m2.log() {
		if strings.HasPrefix(c, "setting ") {
			t.Fatalf("wrote %q to a module without the key", c)
		}
	}
	if d2.Capabilities().BiasTee {
		t.Fatal("switch offered for a module without the key")
	}
	if err := d2.SetBiasTee(true); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("SetBiasTee without key: %v", err)
	}
	if _, err := d2.BiasTee(); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("BiasTee without key: %v", err)
	}
}

func hasCall(t *testing.T, got []string, want string) {
	t.Helper()
	for _, c := range got {
		if c == want {
			return
		}
	}
	t.Fatalf("calls %v lack %q", got, want)
}

func TestOpen_SequenceAndCaps(t *testing.T) {
	m := newMock()
	d, err := openWith(m, Options{Args: "soapy:driver=rtlsdr,serial=00000001"})
	if err != nil {
		t.Fatal(err)
	}
	want := "enumerate driver=rtlsdr,serial=00000001,make driver=rtlsdr,serial=00000001,rates,range,gains,setting biastee=false,rate 2048000"
	if got := strings.Join(m.log(), ","); got != want {
		t.Fatalf("calls %s", got)
	}
	c := d.Capabilities()
	if len(c.SampleRates) != 3 || c.SampleRates[0] != 250000 || c.FreqMaxHz != 1766000000 || c.GainStages[0].Name != "TUNER" || c.Formats[0] != driver.FormatCS16 {
		t.Fatalf("caps %+v", c)
	}
}

func TestOpen_Errors(t *testing.T) {
	if _, err := openWith(newMock(), Options{Args: "driver=airspy"}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("no match: %v", err)
	}
	m := newMock()
	m.makeErr = "usb_claim_interface error -6 (device busy)"
	if _, err := openWith(m, Options{Args: "driver=rtlsdr"}); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("busy: %v", err)
	}
	if _, err := openWith(newMock(), Options{Format: driver.FormatCU8}); err == nil {
		t.Fatal("cu8 accepted")
	}
}

func TestSetters(t *testing.T) {
	m := newMock()
	d, _ := openWith(m, Options{})
	m.reset()
	_ = d.SetGain(driver.GainSpec{Mode: driver.GainAuto})
	_ = d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 29.7})
	_ = d.SetGain(driver.GainSpec{Mode: driver.GainStages, Stages: map[string]float64{"TUNER": 20}})
	_ = d.SetCenter(121500000)
	_ = d.SetPPM(-3)
	_ = d.SetBiasTee(true)
	_ = d.SetAntenna("RX")
	_ = d.WriteSetting("rfnotch_ctrl", "true")
	want := "gainmode true,gainmode false,gain 29.7,gainmode false,element TUNER 20.0,freq 121500000,ppm -3,setting biastee=true," +
		"antenna RX,setting rfnotch_ctrl=true"
	if got := strings.Join(m.log(), ","); got != want {
		t.Fatalf("calls %s\nwant  %s", got, want)
	}
	if err := d.SetAntenna("NONE"); err == nil {
		t.Fatal("an antenna the module refused was accepted")
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainStages, Stages: map[string]float64{"LNA": 1}}); err == nil {
		t.Fatal("unknown element accepted")
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainIndex}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("index: %v", err)
	}
	if err := d.SetCenter(10); err == nil {
		t.Fatal("10 Hz accepted")
	}
	m.noCorr = true
	if err := d.SetPPM(1); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("no correction: %v", err)
	}
}

func TestStream_BlocksOverflowLostAndCleanup(t *testing.T) {
	m := newMock()
	m.reads = []int32{1024, errTimeout, errOverflow, 512, errStream}
	d, _ := openWith(m, Options{BlockSamples: 1024})
	_ = d.SetCenter(118000000)
	c := &collect{}
	if err := d.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), c); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("second Start: %v", err)
	}
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end on STREAM_ERROR")
	}
	if !errors.Is(d.Err(), driver.ErrLost) || !strings.Contains(d.Err().Error(), "STREAM_ERROR") {
		t.Fatalf("err %v", d.Err())
	}
	if c.n() != 2 || c.blocks[0].Seq != 0 || c.blocks[1].Seq != 2 || c.blocks[1].Len() != 512 || d.Overflows() != 1 {
		t.Fatalf("blocks %d overflows %d", c.n(), d.Overflows())
	}
	if c.blocks[0].Format != driver.FormatCS16 || c.blocks[0].Center != 118000000 || c.blocks[0].Retuned {
		t.Fatalf("metadata %+v", c.blocks[0])
	}
	_ = d.Close()
	_ = d.Close()
	hasSeq := strings.Join(m.log(), ",")
	if !strings.Contains(hasSeq, "setup CS16,activate") || !strings.HasSuffix(hasSeq, "deactivate,closestream,unmake") || m.unmakes != 1 {
		t.Fatalf("lifecycle calls %s (unmakes %d)", hasSeq, m.unmakes)
	}
	if err := d.SetCenter(1e8); !errors.Is(err, errClosed) {
		t.Fatalf("after Close: %v", err)
	}
}

func TestStream_CancelStopsAndSetupFailure(t *testing.T) {
	m := newMock()
	d, _ := openWith(m, Options{Format: driver.FormatCF32})
	ctx, cancel := context.WithCancel(context.Background())
	_ = d.Start(ctx, releaseSink{})
	if err := d.SetSampleRate(2400000); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("rate while streaming: %v", err)
	}
	cancel()
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("cancel")
	}
	if d.Err() != nil {
		t.Fatal(d.Err())
	}
	_ = d.Close()
	if !strings.Contains(strings.Join(m.log(), ","), "setup CF32") {
		t.Fatal("CF32 not requested")
	}
	m2 := newMock()
	m2.setupErr = "no such format"
	d2, _ := openWith(m2, Options{})
	if err := d2.Start(context.Background(), releaseSink{}); err == nil || !strings.Contains(err.Error(), "no such format") {
		t.Fatalf("setup failure: %v", err)
	}
}

func TestStep_DoesNotAllocate(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under -race")
	}
	m := newMock()
	m.reads = make([]int32, 1000)
	for i := range m.reads {
		m.reads[i] = 4096
	}
	d, _ := openWith(m, Options{BlockSamples: 4096})
	s := &stream{d: d, sink: releaseSink{}, pool: d.pool, rate: 2048000, format: driver.FormatCS16, rd: d.lib.newReader(d.h, 1)}
	s.step()
	if a := testing.AllocsPerRun(200, func() { s.step() }); a != 0 {
		t.Fatalf("read loop allocates %.1f per block", a)
	}
}

func TestLoad_MissingLibraryIsUnavailable(t *testing.T) {
	loadMu.Lock()
	already := loaded != nil
	loadMu.Unlock()
	if already {
		t.Skip("a real SoapySDR is loaded in this process")
	}
	saved := libSpec
	t.Cleanup(func() { libSpec = saved })
	libSpec.Files = native.Names{Linux: []string{"libSoapySDR-fd-absent.so"}, Windows: []string{"SoapySDR-fd-absent.dll"}, Darwin: []string{"libSoapySDR-fd-absent.dylib"}}
	if _, err := Open(Options{LibPath: testtmp.Dir(t)}); !errors.Is(err, driver.ErrUnavailable) || !strings.Contains(err.Error(), "SoapySDR") {
		t.Fatalf("Open: %v", err)
	}
	if _, err := List(""); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("List: %v", err)
	}
}
