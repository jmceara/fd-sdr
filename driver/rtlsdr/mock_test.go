package rtlsdr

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

// r820tTenths is the R820T gain table librtlsdr reports (tenths of dB).
var r820tTenths = []int32{0, 9, 14, 27, 37, 77, 87, 125, 144, 157, 166, 197, 207, 229, 254, 280, 297, 328, 338, 364, 372, 386, 402, 421, 434, 439, 445, 480, 496}

// mockLib records calls and answers from its fields.
type mockLib struct {
	mu      sync.Mutex
	calls   []string
	devices []usbStrings
	listRC  int32
	openRC  int32
	tuner   int32
	eeprom  byte
	noBias  bool
	ppmRC   int32
	rate    uint32
	closes  int
	direct  int32

	// sync reads: each read fills the buffer with fill and returns readRC
	// after reads reach failAfter (0 = never fail).
	reads     int
	failAfter int
	readRC    int32

	// async: buffers to deliver, then wait for cancel (unless endAtOnce).
	asyncBufs [][]byte
	endAtOnce bool
	cancelCh  chan struct{}
	cancelled sync.Once
	// cancelSlow keeps each rtlsdr_cancel_async call running a little after
	// the loop has returned; inCancel counts calls in flight, and close
	// records "close during cancel" when one is still running.
	cancelSlow int // scheduler yields inside each cancel call
	inCancel   atomic.Int32
}

func newMock(devs ...string) *mockLib {
	m := &mockLib{tuner: tunerR820T, eeprom: 0xA5 | eepromIRFlag, cancelCh: make(chan struct{})}
	for _, s := range devs {
		m.devices = append(m.devices, usbStrings{Manufacturer: "Realtek", Product: "RTL2838UHIDIR", Serial: s})
	}
	return m
}

func (m *mockLib) rec(format string, a ...any) {
	m.mu.Lock()
	m.calls = append(m.calls, fmt.Sprintf(format, a...))
	m.mu.Unlock()
}

func (m *mockLib) log() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

func (m *mockLib) reset() {
	m.mu.Lock()
	m.calls = nil
	m.mu.Unlock()
}

func (m *mockLib) deviceCount() uint32 { m.rec("count"); return uint32(len(m.devices)) }
func (m *mockLib) deviceUSBStrings(i uint32) (usbStrings, int32) {
	m.rec("strings %d", i)
	if m.listRC != 0 {
		return usbStrings{}, m.listRC
	}
	return m.devices[i], 0
}
func (m *mockLib) open(i uint32) (handle, int32) {
	m.rec("open %d", i)
	if m.openRC != 0 {
		return 0, m.openRC
	}
	return handle(100 + i), 0
}
func (m *mockLib) close(handle) int32 {
	if m.inCancel.Load() > 0 {
		m.rec("close during cancel")
	}
	m.rec("close")
	m.mu.Lock()
	m.closes++
	m.mu.Unlock()
	return 0
}
func (m *mockLib) usbStrings(h handle) (usbStrings, int32) {
	m.rec("usbstrings")
	return m.devices[int(h)-100], 0
}
func (m *mockLib) readEEPROM(_ handle, off uint8, buf []byte) int32 {
	m.rec("eeprom %d", off)
	buf[0] = m.eeprom
	return int32(len(buf))
}
func (m *mockLib) tunerType(handle) int32 { m.rec("tuner"); return m.tuner }
func (m *mockLib) tunerGains(handle) ([]int32, int32) {
	m.rec("gains")
	return append([]int32(nil), r820tTenths...), 0
}
func (m *mockLib) setSampleRate(_ handle, r uint32) int32 { m.rec("rate %d", r); m.rate = r; return 0 }
func (m *mockLib) sampleRate(handle) uint32               { m.rec("getrate"); return m.rate }
func (m *mockLib) setCenterFreq(_ handle, hz uint32) int32 {
	m.rec("freq %d", hz)
	return 0
}
func (m *mockLib) setFreqCorrection(_ handle, p int32) int32 { m.rec("ppm %d", p); return m.ppmRC }
func (m *mockLib) setTunerGainMode(_ handle, man bool) int32 {
	m.rec("gainmode %v", man)
	return 0
}
func (m *mockLib) setTunerGain(_ handle, g int32) int32 { m.rec("gain %d", g); return 0 }
func (m *mockLib) setAGCMode(_ handle, on bool) int32   { m.rec("agc %v", on); return 0 }
func (m *mockLib) hasBiasTee() bool                     { return !m.noBias }
func (m *mockLib) setBiasTee(_ handle, on bool) int32   { m.rec("bias %v", on); return 0 }
func (m *mockLib) setDirectSampling(_ handle, x int32) int32 {
	m.rec("direct %d", x)
	m.mu.Lock()
	m.direct = x
	m.mu.Unlock()
	return 0
}
func (m *mockLib) directSampling(handle) int32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.direct
}
func (m *mockLib) setOffsetTuning(_ handle, on bool) int32 { m.rec("offset %v", on); return 0 }
func (m *mockLib) hasTunerBandwidth() bool                 { return true }
func (m *mockLib) setTunerBandwidth(_ handle, hz uint32) int32 {
	m.rec("bandwidth %d", hz)
	return 0
}
func (m *mockLib) setTestMode(_ handle, on bool) int32 { m.rec("testmode %v", on); return 0 }
func (m *mockLib) resetBuffer(handle) int32            { m.rec("reset"); return 0 }
func (m *mockLib) newReader(handle) reader             { return &mockReader{m: m} }

func (m *mockLib) readAsync(_ handle, id uintptr, n, l uint32) int32 {
	m.rec("readasync %d %d", n, l)
	for _, b := range m.asyncBufs {
		dispatch(id, b)
	}
	if m.endAtOnce {
		return rcNoDevice
	}
	<-m.cancelCh
	return 0
}

func (m *mockLib) cancelAsync(handle) int32 {
	m.inCancel.Add(1)
	defer m.inCancel.Add(-1)
	m.cancelled.Do(func() { close(m.cancelCh) })
	for i := 0; i < m.cancelSlow; i++ {
		runtime.Gosched()
	}
	return 0
}

type mockReader struct {
	m    *mockLib
	fill byte
}

func (r *mockReader) read(buf []byte) (int, int32) {
	r.m.reads++
	if r.m.failAfter > 0 && r.m.reads > r.m.failAfter {
		return 0, r.m.readRC
	}
	r.fill++
	for i := range buf {
		buf[i] = r.fill
	}
	return len(buf), 0
}

// collect is a sink that keeps copies of the metadata.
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

// releaseSink drops every block at once (allocation tests).
type releaseSink struct{}

func (releaseSink) Push(b *driver.Block) { b.Release() }

func hasSeq(t *testing.T, got []string, want ...string) {
	t.Helper()
	j := 0
	for _, c := range got {
		if j < len(want) && c == want[j] {
			j++
		}
	}
	if j != len(want) {
		t.Fatalf("calls %v do not contain, in order, %v (stopped at %q)", got, want, want[j])
	}
}

func TestOpen_BySerialSequence(t *testing.T) {
	m := newMock("00000001", "AIRBAND1")
	d, err := openWith(m, Options{Serial: "AIRBAND1"})
	if err != nil {
		t.Fatal(err)
	}
	hasSeq(t, m.log(), "count", "strings 0", "strings 1", "open 1", "usbstrings", "bias false",
		"eeprom 7", "tuner", "gains", "rate 2048000", "getrate")
	inf := d.Info()
	if inf.ID != "rtl-AIRBAND1" || inf.Serial != "AIRBAND1" || inf.Tuner != "R820T" || inf.Driver != "rtlsdr" {
		t.Fatalf("info %+v", inf)
	}
	c := d.Capabilities()
	if len(c.GainsDB) != 29 || c.GainsDB[0] != 0 || c.GainsDB[28] != 49.6 || !c.AutoGain || !c.BiasTee {
		t.Fatalf("caps %+v", c)
	}
	if c.FreqMinHz != 500000 || c.FreqMaxHz != 1766000000 || c.Formats[0] != driver.FormatCU8 {
		t.Fatalf("caps range %+v", c)
	}
	if d.BiasTeeForced() || c.BiasTeeLocked {
		t.Fatal("IR flag set: bias-tee must not be forced")
	}
}

func TestOpen_BiasTeeOnWhenConfigured(t *testing.T) {
	m := newMock("x")
	if _, err := openWith(m, Options{BiasTee: true, TestMode: true, RTLAGC: true}); err != nil {
		t.Fatal(err)
	}
	hasSeq(t, m.log(), "open 0", "bias true", "agc true", "testmode true")
}

// rtlsdr_set_agc_mode and rtlsdr_set_testmode write the same RTL2832 register:
// the AGC write that follows every gain change ended test mode, and the bench
// counter then slipped on every byte (Windows x64 and Pi).
func TestSetGain_KeepsTestMode_RegressionAGCClearsCounter(t *testing.T) {
	m := newMock("a")
	d, err := openWith(m, Options{TestMode: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []driver.GainSpec{{Mode: driver.GainAuto}, {Mode: driver.GainDB, DB: 15}} {
		m.reset()
		if err := d.SetGain(g); err != nil {
			t.Fatal(err)
		}
		got := m.log()
		if len(got) == 0 || got[len(got)-1] != "testmode true" {
			t.Fatalf("gain %+v: test mode not re-applied after the AGC write: %v", g, got)
		}
	}
	m.reset()
	_ = d.SetRTLAGC(true)
	if got := m.log(); strings.Join(got, ",") != "agc true,testmode true" {
		t.Fatalf("SetRTLAGC calls %v", got)
	}
	// Without test mode nothing extra is written.
	m2 := newMock("a")
	d2, _ := openWith(m2, Options{})
	m2.reset()
	_ = d2.SetGain(driver.GainSpec{Mode: driver.GainAuto})
	if got := m2.log(); strings.Join(got, ",") != "gainmode false,agc false" {
		t.Fatalf("calls without test mode %v", got)
	}
}

func TestOpen_ErrorsAreMapped(t *testing.T) {
	cases := []struct {
		name string
		m    *mockLib
		o    Options
		want error
	}{
		{"no unit", newMock(), Options{}, driver.ErrNotFound},
		{"serial absent", newMock("a"), Options{Serial: "zz"}, driver.ErrNotFound},
		{"index past list", newMock("a"), Options{Index: 3}, driver.ErrNotFound},
		{"busy", func() *mockLib { m := newMock("a"); m.openRC = rcBusy; return m }(), Options{}, driver.ErrBusy},
		{"access", func() *mockLib { m := newMock("a"); m.openRC = rcAccess; return m }(), Options{}, driver.ErrBusy},
		{"gone", func() *mockLib { m := newMock("a"); m.openRC = rcNoDevice; return m }(), Options{}, driver.ErrLost},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := openWith(c.m, c.o)
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
	if _, err := openWith(newMock("a"), Options{Rate: 500000}); err == nil {
		t.Fatal("rate in the resampler gap accepted")
	}
	if _, err := openWith(newMock("a"), Options{BlockBytes: 1000}); err == nil {
		t.Fatal("block size not multiple of 512 accepted")
	}
}

func TestSetGain_ManualModeThenGainThenRTLAGC(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{})
	m.reset()
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 30}); err != nil {
		t.Fatal(err)
	}
	if got := m.log(); strings.Join(got, ",") != "gainmode true,gain 297,agc false" {
		t.Fatalf("calls %v", got)
	}
	_ = d.SetRTLAGC(true)
	m.reset()
	_ = d.SetGain(driver.GainSpec{Mode: driver.GainAuto})
	if got := m.log(); strings.Join(got, ",") != "gainmode false,agc true" {
		t.Fatalf("auto calls %v", got)
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: 5}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("index gain: %v", err)
	}
}

func TestSetPPM_UnchangedValueIsSuccess(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{})
	m.ppmRC = rcRefused
	if err := d.SetPPM(3); err != nil {
		t.Fatalf("-2 must be success: %v", err)
	}
	m.ppmRC = rcFailed
	if err := d.SetPPM(3); err == nil {
		t.Fatal("-1 must fail")
	}
	if err := d.SetPPM(5000); err == nil {
		t.Fatal("ppm bound not checked")
	}
}

func TestBiasTee_ForcedByEEPROMCannotBeSwitchedOff(t *testing.T) {
	m := newMock("a")
	m.eeprom = 0x00 // IR endpoint flag clear
	d, _ := openWith(m, Options{})
	if !d.BiasTeeForced() || !d.Capabilities().BiasTeeLocked {
		t.Fatal("forced bias-tee not detected / not in Capabilities")
	}
	if err := d.SetBiasTee(false); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("switching a forced bias-tee off: %v", err)
	}
	if err := d.SetBiasTee(true); err != nil {
		t.Fatal(err)
	}
	m2 := newMock("a")
	m2.noBias = true
	d2, _ := openWith(m2, Options{})
	if err := d2.SetBiasTee(true); !errors.Is(err, driver.ErrUnavailable) || d2.Capabilities().BiasTee {
		t.Fatalf("library without set_bias_tee: %v", err)
	}
}

func TestOffsetTuningAndDirectSampling(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{})
	if err := d.SetOffsetTuning(true); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("offset tuning on R820T must be refused: %v", err)
	}
	m.tuner = tunerE4000
	d2, _ := openWith(m, Options{})
	if err := d2.SetOffsetTuning(true); err != nil {
		t.Fatal(err)
	}
	if err := d.SetDirectSampling(2); err != nil {
		t.Fatal(err)
	}
	if c := d.Capabilities(); c.FreqMaxHz != 28800000 {
		t.Fatalf("direct sampling range %d", c.FreqMaxHz)
	}
	if err := d.SetCenter(100000000); err == nil {
		t.Fatal("100 MHz accepted on the Q input")
	}
	if err := d.SetDirectSampling(7); err == nil {
		t.Fatal("mode 7 accepted")
	}
}

func TestStep_RetunedMarksTheFirstBlockAfterSetCenter(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{BlockBytes: 1024, Mode: ReadSync})
	c := &collect{}
	s, err := newStream(d, c)
	if err != nil {
		t.Fatal(err)
	}
	if !s.step() {
		t.Fatal("step failed")
	}
	if err := d.SetCenter(118100000); err != nil {
		t.Fatal(err)
	}
	s.step()
	s.step()
	if c.n() != 3 {
		t.Fatalf("%d blocks", c.n())
	}
	b := c.blocks
	// Block 0 is the stream's first block: settling too (see the regression test below).
	if !b[0].Retuned || !b[1].Retuned || b[2].Retuned {
		t.Fatalf("retuned flags %v %v %v", b[0].Retuned, b[1].Retuned, b[2].Retuned)
	}
	if b[1].Center != 118100000 || b[2].Seq != 2 || b[0].Rate != DefaultRate || b[0].Len() != 512 {
		t.Fatalf("metadata %+v", b[1])
	}
	if b[0].Format != driver.FormatCU8 || b[0].Samples[0] != 1 || b[2].Samples[0] != 3 {
		t.Fatal("samples not from the reader")
	}
}

// The first block after Start held a stale counter byte on every unit on the
// bench (Windows x64 and both Pis: exactly one test-mode slip, always inside
// block 0), so the stream's first block is marked Retuned (settling, discard)
// like the first block after a retune.
func TestStep_FirstBlockOfAStreamIsSettling_RegressionStaleStartBytes(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{BlockBytes: 1024, Mode: ReadSync})
	c := &collect{}
	s, err := newStream(d, c)
	if err != nil {
		t.Fatal(err)
	}
	s.step()
	s.step()
	if !c.blocks[0].Retuned || c.blocks[1].Retuned {
		t.Fatalf("retuned flags %v %v", c.blocks[0].Retuned, c.blocks[1].Retuned)
	}
	// Async delivery goes through the same emit.
	c2 := &collect{}
	d2, _ := openWith(newMock("a"), Options{BlockBytes: 1024})
	s2, err := newStream(d2, c2)
	if err != nil {
		t.Fatal(err)
	}
	defer unregister(s2.slot)
	s2.deliver(make([]byte, 2048))
	if c2.n() != 2 || !c2.blocks[0].Retuned || c2.blocks[1].Retuned {
		t.Fatalf("async: %d blocks", c2.n())
	}
}

// One Windows run crashed inside rtlsdr_close (access violation) after an
// async stream ended on its context: both the context watcher and Close
// called rtlsdr_cancel_async, and one call could still be running when
// rtlsdr_close freed the device. Now the watcher is the only canceller and the
// stream waits for it before Done, so Close never overlaps a cancel.
func TestAsync_CloseNeverOverlapsCancel_RegressionCloseCrash(t *testing.T) {
	for i := 0; i < 20; i++ {
		m := newMock("a")
		m.cancelSlow = 200
		d, err := openWith(m, Options{})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		if err := d.Start(ctx, &collect{}); err != nil {
			t.Fatal(err)
		}
		cancel() // the stream ends on its context, as sdrprobe's timeout does
		if i%2 == 0 {
			<-d.Done()
		}
		_ = d.Close()
		for _, c := range m.log() {
			if c == "close during cancel" {
				t.Fatalf("run %d: rtlsdr_close ran while rtlsdr_cancel_async was in flight", i)
			}
		}
	}
}

func TestStep_DoesNotAllocate(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under -race")
	}
	m := newMock("a")
	d, _ := openWith(m, Options{BlockBytes: 16384, Mode: ReadSync})
	s, _ := newStream(d, releaseSink{})
	s.step() // warm the pool
	if a := testing.AllocsPerRun(200, func() { s.step() }); a != 0 {
		t.Fatalf("read loop allocates %.1f per block", a)
	}
}

func TestStream_SyncLostEndsWithErrLost(t *testing.T) {
	m := newMock("a")
	m.failAfter, m.readRC = 5, rcNoDevice
	d, _ := openWith(m, Options{BlockBytes: 512, Mode: ReadSync})
	c := &collect{}
	if err := d.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end")
	}
	if !errors.Is(d.Err(), driver.ErrLost) || c.n() != 5 {
		t.Fatalf("err=%v blocks=%d", d.Err(), c.n())
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycle_StartTwiceRateWhileStreamingCloseIdempotent(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{BlockBytes: 512, Mode: ReadSync})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := d.Start(ctx, releaseSink{}); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, releaseSink{}); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("second Start: %v", err)
	}
	if err := d.SetSampleRate(2400000); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("rate while streaming: %v", err)
	}
	if err := d.SetCenter(121500000); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if m.closes != 1 {
		t.Fatalf("rtlsdr_close called %d times", m.closes)
	}
	if d.Err() != nil {
		t.Fatalf("a requested stop is not a loss: %v", d.Err())
	}
	if err := d.SetCenter(1); !errors.Is(err, errClosed) {
		t.Fatalf("setter after Close: %v", err)
	}
	if err := d.Start(ctx, releaseSink{}); err == nil {
		t.Fatal("Start after Close")
	}
}

func TestStream_ContextCancelStopsSyncLoop(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{BlockBytes: 512, Mode: ReadSync})
	ctx, cancel := context.WithCancel(context.Background())
	_ = d.Start(ctx, releaseSink{})
	cancel()
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not stop the loop")
	}
	_ = d.Close()
}

func TestAsync_SplitsBuffersIntoBlocksAndStopsOnClose(t *testing.T) {
	m := newMock("a")
	buf := make([]byte, 1536) // 1.5 blocks of 1024
	for i := range buf {
		buf[i] = byte(i)
	}
	m.asyncBufs = [][]byte{buf, buf}
	d, _ := openWith(m, Options{BlockBytes: 1024, AsyncBuffers: 4})
	c := &collect{}
	if err := d.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.n() < 4 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if c.n() != 4 || c.blocks[0].Len() != 512 || c.blocks[1].Len() != 256 || c.blocks[3].Seq != 3 {
		t.Fatalf("blocks %d", c.n())
	}
	if c.blocks[1].Samples[0] != byte(1024%256) {
		t.Fatal("second block does not continue the buffer")
	}
	hasSeq(t, m.log(), "reset", "readasync 4 1024")
	if d.Err() != nil {
		t.Fatalf("requested stop reported as %v", d.Err())
	}
	for i := range streams {
		if streams[i].Load() != nil {
			t.Fatal("async slot not released")
		}
	}
}

func TestAsync_LoopEndingOnItsOwnIsLost(t *testing.T) {
	m := newMock("a")
	m.endAtOnce = true
	d, _ := openWith(m, Options{BlockBytes: 1024})
	_ = d.Start(context.Background(), releaseSink{})
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end")
	}
	if !errors.Is(d.Err(), driver.ErrLost) {
		t.Fatalf("err %v", d.Err())
	}
	_ = d.Close()
}

func TestList_DoesNotOpenAndMarksUnreadableUnits(t *testing.T) {
	m := newMock("00000001", "")
	got := list(m)
	if len(got) != 2 || got[0].ID != "rtl-00000001" || got[1].ID != "rtl-idx1" || got[0].Name != "Realtek RTL2838UHIDIR" {
		t.Fatalf("list %+v", got)
	}
	for _, c := range m.log() {
		if strings.HasPrefix(c, "open") {
			t.Fatal("List opened a unit")
		}
	}
	m.listRC = rcAccess
	if got := list(m); !strings.HasPrefix(got[0].Name, "Unidentified") {
		t.Fatalf("unreadable unit: %+v", got[0])
	}
}

func TestCapsHelpers(t *testing.T) {
	g := gainTable(tunerR820T, []int32{100, 0, 100, 496})
	if len(g) != 3 || g[0] != 0 || g[2] != 49.6 {
		t.Fatalf("gainTable %v", g)
	}
	if gainTable(tunerFC2580, []int32{0}) != nil {
		t.Fatal("FC2580 placeholder table kept")
	}
	if nearestTenths([]float64{0, 19.7, 20.7}, 20.3) != 207 {
		t.Fatal("nearest gain")
	}
	for r, ok := range map[int]bool{225000: false, 250000: true, 500000: false, 2048000: true, 3200001: false} {
		if validRate(r) != ok {
			t.Errorf("validRate(%d) != %v", r, ok)
		}
	}
}

func TestLoad_MissingLibraryIsUnavailable(t *testing.T) {
	loadMu.Lock()
	already := loaded != nil
	loadMu.Unlock()
	if already {
		t.Skip("a real librtlsdr is loaded in this process")
	}
	saved := libSpec
	t.Cleanup(func() { libSpec = saved })
	libSpec.Files = native.Names{Linux: []string{"librtlsdr-fd-absent.so"}, Windows: []string{"rtlsdr-fd-absent.dll"}, Darwin: []string{"librtlsdr-fd-absent.dylib"}}
	_, err := Open(Options{LibPath: testtmp.Dir(t)})
	if !errors.Is(err, driver.ErrUnavailable) || !strings.Contains(err.Error(), "librtlsdr") {
		t.Fatalf("want Unavailable naming librtlsdr, got %v", err)
	}
	if _, err := List(testtmp.Dir(t)); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("List: %v", err)
	}
}

// BlockBytes 0 sizes blocks to about 32 ms at the rate the stream starts with
// (64–256 KiB), and re-sizes them when the rate changed after Open.
func TestAutoBlockBytes_FollowsTheStartRate(t *testing.T) {
	for _, c := range []struct{ rate, want int }{
		{250000, 64 << 10}, {1024000, 64 << 10}, {1200000, 80 << 10},
		{2048000, 128 << 10}, {2400000, 160 << 10}, {3200000, 208 << 10}, {9000000, 320 << 10},
	} {
		if got := AutoBlockBytes(c.rate); got != c.want {
			t.Errorf("AutoBlockBytes(%d) = %d, want %d", c.rate, got, c.want)
		}
	}
	m := newMock("a")
	d, err := openWith(m, Options{Rate: 2048000})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Pool().Get().Samples) != 128<<10 {
		t.Fatal("pool not sized for 2.048 MS/s at Open")
	}
	if err := d.SetSampleRate(1024000); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), &collect{}); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	hasSeq(t, m.log(), "reset", fmt.Sprintf("readasync %d %d", defaultAsyncBuffers, 64<<10))
}

// A block length set before Start sizes the blocks of that stream: 80 ms at
// 2.048 MS/s is 320 KiB; 0 goes back to the default.
func TestSetBlockDuration_SizesTheNextStart(t *testing.T) {
	if got := BlockBytesFor(2048000, 80*time.Millisecond); got != 320<<10 {
		t.Errorf("BlockBytesFor(2.048 MS/s, 80 ms) = %d, want %d", got, 320<<10)
	}
	for _, c := range []struct {
		dur  time.Duration
		want int
	}{{80 * time.Millisecond, 320 << 10}, {0, 128 << 10}} {
		m := newMock("a")
		d, err := openWith(m, Options{Rate: 2048000})
		if err != nil {
			t.Fatal(err)
		}
		d.SetBlockDuration(c.dur)
		if err := d.Start(context.Background(), &collect{}); err != nil {
			t.Fatal(err)
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		hasSeq(t, m.log(), "reset", fmt.Sprintf("readasync %d %d", defaultAsyncBuffers, c.want))
	}
}

// A gain set before the first tune must survive it. The RTL-SDR Blog library
// samples directly by itself while the stored frequency is below the tuner's
// range (0 Hz on a unit just opened) and re-initialises the tuner when a tune
// brings it back, which drops the manual gain: the R820T then ran on its own
// AGC (measured on a Pi: raw noise 20–37 dB up and hunting, every squelch of
// the receiver opening on it). The host applies the gain before the centre.
func TestSetCenter_ReappliesGainLeavingHF_RegressionGainLostOnFirstTune(t *testing.T) {
	m := newMock("a")
	d, err := openWith(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// Before any SetGain a tune writes nothing else.
	m.reset()
	if err := d.SetCenter(118_000_000); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.log(), ","); got != "freq 118000000" {
		t.Fatalf("first tune without a gain: %v", got)
	}

	m = newMock("a")
	if d, err = openWith(m, Options{}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 15.7}); err != nil {
		t.Fatal(err)
	}
	gain := m.log()[len(m.log())-3:] // gainmode true, gain N, agc false
	m.reset()
	if err := d.SetCenter(118_775_000); err != nil {
		t.Fatal(err)
	}
	want := strings.Join(append([]string{"freq 118775000"}, gain...), ",")
	if got := strings.Join(m.log(), ","); got != want {
		t.Fatalf("first tune after SetGain: %v, want %v", got, want)
	}
	// A retune inside the tuner's range (a scan step) leaves the gain alone.
	m.reset()
	if err := d.SetCenter(119_000_000); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.log(), ","); got != "freq 119000000" {
		t.Fatalf("VHF retune: %v", got)
	}
	// Leaving direct sampling re-initialises the tuner too.
	if err := d.SetDirectSampling(2); err != nil {
		t.Fatal(err)
	}
	m.reset()
	if err := d.SetDirectSampling(0); err != nil {
		t.Fatal(err)
	}
	want = strings.Join(append([]string{"direct 0"}, gain...), ",")
	if got := strings.Join(m.log(), ","); got != want {
		t.Fatalf("direct sampling off: %v, want %v", got, want)
	}
}

func TestDirectSampling_AutomaticOnlyWithoutAConverter(t *testing.T) {
	for _, c := range []struct {
		tuner int32
		hz    int64
		want  int
	}{
		{tunerR820T, 8_942_000, driver.DirectQ},
		{tunerR820T, 23_999_999, driver.DirectQ},
		{tunerR820T, 24_000_000, driver.DirectOff},
		{tunerR820T, 136_975_000, driver.DirectOff},
		{tunerR828D, 8_942_000, driver.DirectOff}, // RTL-SDR Blog V4: converter in front
		{tunerE4000, 8_942_000, driver.DirectOff},
	} {
		m := newMock("a")
		m.tuner = c.tuner
		d, _ := openWith(m, Options{})
		if got := d.DirectSamplingFor(c.hz); got != c.want {
			t.Errorf("tuner %d at %d Hz: %d, want %d", c.tuner, c.hz, got, c.want)
		}
	}
}

func TestDirectSampling_NoTunerGainOnTheADCInput(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{})
	if err := d.SetDirectSampling(driver.DirectQ); err != nil {
		t.Fatal(err)
	}
	m.reset()
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 15.7}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.log(), ","); got != "agc false" {
		t.Fatalf("the tuner was written: %s", got)
	}
	if c := d.Capabilities(); len(c.GainsDB) != 0 || c.AutoGain {
		t.Fatalf("gain offered on the ADC input: %+v", c)
	}
	if v, err := d.DirectSampling(); err != nil || v != driver.DirectQ {
		t.Fatalf("read back %d %v", v, err)
	}
	m.reset()
	if err := d.SetDirectSampling(driver.DirectOff); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.log(), ","); !strings.Contains(got, "gain 157") {
		t.Fatalf("the waiting gain was not applied: %s", got)
	}
}

// A block of an asynchronous stream that began capturing before the retune finished is stale even when it is
// delivered after SetCenter returned (and reports the new centre): it must be marked Retuned, every one of them.
func TestAsync_StaleBlocksAfterRetuneAreMarked_RegressionStaleQueue(t *testing.T) {
	m := newMock("a")
	d, _ := openWith(m, Options{BlockBytes: 1024, Mode: ReadAsync})
	c := &collect{}
	s, err := newStream(d, c)
	if err != nil {
		t.Fatal(err)
	}
	defer unregister(s.slot)
	s.lastGen = d.gen.Load()
	if err := d.SetCenter(118100000); err != nil {
		t.Fatal(err)
	}
	d.tuneDoneNs.Store(time.Now().Add(time.Hour).UnixNano()) // the retune "finishes" later than any capture so far
	s.deliver(make([]byte, 4096))
	d.tuneDoneNs.Store(time.Now().Add(-time.Hour).UnixNano()) // and now it is long done
	s.deliver(make([]byte, 2048))
	if c.n() != 6 {
		t.Fatalf("%d blocks", c.n())
	}
	for i, b := range c.blocks {
		if want := i < 4; b.Retuned != want {
			t.Errorf("block %d Retuned=%v want %v", i, b.Retuned, want)
		}
	}
}
