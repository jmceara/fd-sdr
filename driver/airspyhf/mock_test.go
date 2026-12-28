package airspyhf

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/native"
)

type mockLib struct {
	mu      sync.Mutex
	calls   []string
	serials []uint64
	openRC  int32
	rates   []uint32
	ppb     int32
	bias    int32 // antenna feeds the unit reports; 0 = none

	// stream: transfers are fed through onTransfer from a "library thread".
	transfers [][]byte
	xfers     []*transfer
	dropped   []uint64
	streaming atomic.Bool
	unplug    bool // stop streaming on its own after the transfers
	fed       chan struct{}
}

func newMock(serials ...uint64) *mockLib {
	return &mockLib{serials: serials, rates: []uint32{912000, 192000, 768000}, fed: make(chan struct{})}
}

func (m *mockLib) rec(f string, a ...any) {
	m.mu.Lock()
	m.calls = append(m.calls, fmt.Sprintf(f, a...))
	m.mu.Unlock()
}

func (m *mockLib) log() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.calls, ",")
}

func (m *mockLib) reset() { m.mu.Lock(); m.calls = nil; m.mu.Unlock() }

func (m *mockLib) listDevices() ([]uint64, int32) { return m.serials, 0 }
func (m *mockLib) openSN(s uint64) (handle, int32) {
	m.rec("open %X", s)
	if m.openRC != 0 {
		return 0, m.openRC
	}
	return 7, 0
}
func (m *mockLib) close(handle) int32                      { m.rec("close"); return 0 }
func (m *mockLib) sampleRates(handle) ([]uint32, int32)    { return m.rates, 0 }
func (m *mockLib) setSampleRate(_ handle, r uint32) int32  { m.rec("rate %d", r); return 0 }
func (m *mockLib) version(handle) (string, int32)          { return "R3.0.7\x00", 0 }
func (m *mockLib) setFreq(_ handle, hz uint32) int32       { m.rec("freq %d", hz); return 0 }
func (m *mockLib) calibration(handle) (int32, int32)       { return m.ppb, 0 }
func (m *mockLib) setCalibration(_ handle, p int32) int32  { m.rec("cal %d", p); return 0 }
func (m *mockLib) setAGC(_ handle, on bool) int32          { m.rec("agc %v", on); return 0 }
func (m *mockLib) setAGCThreshold(_ handle, hi bool) int32 { m.rec("threshold %v", hi); return 0 }
func (m *mockLib) setATT(_ handle, i uint8) int32          { m.rec("att %d", i); return 0 }
func (m *mockLib) setLNA(_ handle, on bool) int32          { m.rec("lna %v", on); return 0 }
func (m *mockLib) setBiasTee(_ handle, on bool) int32      { m.rec("bias %v", on); return 0 }
func (m *mockLib) isStreaming(handle) bool                 { return m.streaming.Load() }
func (m *mockLib) biasTeeCount(handle) (int32, int32) {
	if m.bias == 0 {
		return 0, rcUnsupported
	}
	return m.bias, 0
}

// transfer builds an airspyhf_transfer_t in Go memory (64-bit layout).
type transfer [48]byte

func (m *mockLib) start(_ handle, id uintptr) int32 {
	m.rec("start")
	m.streaming.Store(true)
	go func() { // the library's consumer thread
		for i, data := range m.transfers {
			t := new(transfer)
			m.xfers = append(m.xfers, t) // keep it on the heap: only its uintptr travels
			binary.LittleEndian.PutUint64(t[transferCtxOff:], uint64(id))
			binary.LittleEndian.PutUint64(t[transferSamples:], uint64(uintptr(unsafe.Pointer(&data[0]))))
			binary.LittleEndian.PutUint32(t[transferCountOff:], uint32(len(data)/8))
			if i < len(m.dropped) {
				binary.LittleEndian.PutUint64(t[transferDropOff:], m.dropped[i])
			}
			if onTransfer(uintptr(unsafe.Pointer(&t[0]))) != 0 {
				break
			}
		}
		close(m.fed)
		if m.unplug {
			m.streaming.Store(false)
		}
	}()
	return 0
}

func (m *mockLib) stop(handle) int32 {
	m.rec("stop")
	<-m.fed // airspyhf_stop joins the threads
	m.streaming.Store(false)
	return 0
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

func TestOpen_RatesCapabilitiesAndNoBiasTee(t *testing.T) {
	m := newMock(0x1234, 0xABCD)
	d, err := openWith(m, Options{Serial: "000000000000ABCD", Rate: 768000, AGCThresholdHigh: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.log(); got != "open ABCD,rate 768000,threshold true,att 0,lna false,agc true" {
		t.Fatalf("calls %s", got)
	}
	c := d.Capabilities()
	if len(c.SampleRates) != 3 || c.SampleRates[0] != 192000 || c.Formats[0] != driver.FormatCF32 ||
		c.FreqMinHz != 500 || c.FreqMaxHz != 260000000 || c.BiasTee || !c.AutoGain || !c.PPM {
		t.Fatalf("caps %+v", c)
	}
	if d.Info().ID != "airspyhf-000000000000ABCD" || d.Firmware() != "R3.0.7" {
		t.Fatalf("info %+v %q", d.Info(), d.Firmware())
	}
	if err := d.SetBiasTee(false); err != nil {
		t.Fatalf("off on a unit without feed: %v", err)
	}
	if err := d.SetBiasTee(true); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("on: %v", err)
	}
	if _, err := openWith(newMock(1), Options{BiasTee: true}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("bias at open without feed: %v", err)
	}
}

func TestBiasTee_WrittenAtOpenAndOffOnClose(t *testing.T) {
	m := newMock(1)
	m.bias = 1
	d, err := openWith(m, Options{BiasTee: true})
	if err != nil {
		t.Fatal(err)
	}
	if !d.Capabilities().BiasTee {
		t.Fatal("capability missing")
	}
	_ = d.Close()
	if got := m.log(); !strings.HasPrefix(got, "open 1,bias true,") || !strings.HasSuffix(got, "bias false,close") {
		t.Fatalf("calls %s", got)
	}
}

func TestOpen_ErrorsMapped(t *testing.T) {
	m := newMock(5)
	m.openRC = rcError
	if _, err := openWith(m, Options{}); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("listed but not openable: %v", err)
	}
	m2 := newMock(5)
	m2.openRC = rcError
	if _, err := openWith(m2, Options{Serial: "9"}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("unknown serial: %v", err)
	}
	if _, err := openWith(newMock(), Options{}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("no unit: %v", err)
	}
	if _, err := openWith(newMock(1), Options{Serial: "xyz"}); err == nil {
		t.Fatal("non-hex serial accepted")
	}
	if _, err := openWith(newMock(1), Options{Rate: 2400000}); err == nil {
		t.Fatal("a rate the unit does not list was accepted")
	}
}

func TestSetCenter_TwoRangesWithAGap(t *testing.T) {
	m := newMock(1)
	d, _ := openWith(m, Options{})
	for _, hz := range []int64{500, 8_942_000, 31_000_000, 60_000_000, 136_975_000} {
		if err := d.SetCenter(hz); err != nil {
			t.Fatalf("%d: %v", hz, err)
		}
	}
	for _, hz := range []int64{499, 31_000_001, 59_999_999, 260_000_001} {
		if err := d.SetCenter(hz); err == nil {
			t.Fatalf("%d accepted", hz)
		}
	}
}

func TestSetGain_AGCAttenuatorAndPreamplifier(t *testing.T) {
	m := newMock(1)
	d, _ := openWith(m, Options{})
	stages := func(s map[string]float64) driver.GainSpec { return driver.GainSpec{Mode: driver.GainStages, Stages: s} }
	for _, c := range []struct {
		g    driver.GainSpec
		want string
	}{
		{driver.GainSpec{Mode: driver.GainAuto}, "agc true"},
		{stages(map[string]float64{StageATT: 18}), "agc false,att 3"},
		{stages(map[string]float64{StageLNA: 6}), "lna true"},
		{stages(map[string]float64{StageLNA: 0}), "lna false"},
		{stages(map[string]float64{StageAGC: 1, StageThreshold: 1, StageLNA: 6}), "threshold true,agc true,lna true"},
		{stages(map[string]float64{StageAGC: 0, StageThreshold: 0, StageATT: 12, StageLNA: 0}), "threshold false,agc false,att 2,lna false"},
	} {
		m.reset()
		if err := d.SetGain(c.g); err != nil || m.log() != c.want {
			t.Fatalf("%+v: %q, %v; want %q", c.g, m.log(), err, c.want)
		}
	}
	m.reset()
	for _, bad := range []map[string]float64{{StageATT: 54}, {StageLNA: 7}, {StageAGC: 2}, {"VGA": 1}} {
		if err := d.SetGain(stages(bad)); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
	if m.log() != "" {
		t.Fatalf("a refused request reached the unit: %s", m.log())
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 20}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("dB gain: %v", err)
	}
}

func TestSetPPM_AddsToTheStoredCalibration(t *testing.T) {
	m := newMock(1)
	m.ppb = -250
	d, _ := openWith(m, Options{})
	if d.StoredPPB() != -250 {
		t.Fatalf("stored %d", d.StoredPPB())
	}
	m.reset()
	_ = d.SetPPM(2)
	_ = d.SetPPM(0)
	if got := m.log(); got != "cal 1750,cal -250" {
		t.Fatalf("calls %s", got)
	}
}

func cf32(n int) []byte {
	b := make([]byte, n*8)
	for i := range b {
		b[i] = byte(i)
	}
	return b
}

func TestStream_TransfersBlocksDropsAndClose(t *testing.T) {
	m := newMock(1)
	m.transfers = [][]byte{cf32(128), cf32(192)}
	m.dropped = []uint64{0, 100}
	d, err := openWith(m, Options{BlockBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	_ = d.SetCenter(8_942_000)
	c := &collect{}
	if err := d.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), c); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("second Start: %v", err)
	}
	if err := d.SetSampleRate(912000); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("rate while streaming: %v", err)
	}
	<-m.fed
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	b := c.blocks // 128 samples = one block of 1024 bytes; 192 = 1024 + 512 bytes
	if len(b) != 3 || b[0].Seq != 0 || b[1].Seq != 2 || b[2].Seq != 3 {
		t.Fatalf("blocks %d: library drop must leave a seq gap", len(b))
	}
	if b[0].Format != driver.FormatCF32 || b[0].Rate != 192000 || b[0].Center != 8_942_000 || b[2].Len() != 64 {
		t.Fatalf("metadata %+v", b[0])
	}
	if d.LibraryDropped() != 100 || d.Err() != nil {
		t.Fatalf("dropped %d err %v", d.LibraryDropped(), d.Err())
	}
	if err := d.Close(); err != nil || strings.Count(m.log(), "close") != 1 {
		t.Fatalf("second Close: %v %s", err, m.log())
	}
	if err := d.SetCenter(10_000_000); !errors.Is(err, errClosed) {
		t.Fatalf("setter after Close: %v", err)
	}
	for i := range streams {
		if streams[i].Load() != nil {
			t.Fatal("slot not released")
		}
	}
}

func TestStream_LibraryStoppingOnItsOwnIsLost(t *testing.T) {
	m := newMock(1)
	m.transfers = [][]byte{cf32(16)}
	m.unplug = true
	d, _ := openWith(m, Options{BlockBytes: 1024})
	_ = d.Start(context.Background(), &collect{})
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not notice the stop")
	}
	if !errors.Is(d.Err(), driver.ErrLost) {
		t.Fatalf("err %v", d.Err())
	}
	_ = d.Close()
}

func TestStream_ContextCancelStops(t *testing.T) {
	m := newMock(1)
	d, _ := openWith(m, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	_ = d.Start(ctx, &collect{})
	cancel()
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not stop the stream")
	}
	if d.Err() != nil {
		t.Fatalf("cancel is not a loss: %v", d.Err())
	}
	_ = d.Close()
}

func TestDispatch_UnknownSlotAsksTheLibraryToStop(t *testing.T) {
	if dispatch(99, 0, 0, 0) != 1 || dispatch(3, 0, 0, 0) != 1 || onTransfer(0) != 1 {
		t.Fatal("a transfer for no stream must stop the library")
	}
}

type releaseSink struct{}

func (releaseSink) Push(b *driver.Block) { b.Release() }

func TestDeliver_DoesNotAllocate(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under -race")
	}
	d, _ := openWith(newMock(1), Options{BlockBytes: 4096})
	s := &stream{d: d, sink: releaseSink{}, pool: d.pool, rate: 912000}
	src := cf32(1024)
	s.deliver(src, 0)
	if a := testing.AllocsPerRun(200, func() { s.deliver(src, 0) }); a != 0 {
		t.Fatalf("callback path allocates %.1f per transfer", a)
	}
}

func TestList(t *testing.T) {
	infos, err := list(newMock(0xA1))
	if err != nil || len(infos) != 1 || infos[0].Serial != "00000000000000A1" || infos[0].Driver != "airspyhf" {
		t.Fatalf("list %v %v", infos, err)
	}
}

func TestLoad_MissingLibraryIsUnavailable(t *testing.T) {
	loadMu.Lock()
	already := loaded != nil
	loadMu.Unlock()
	if already {
		t.Skip("a real libairspyhf is loaded in this process")
	}
	saved := libSpec
	t.Cleanup(func() { libSpec = saved })
	libSpec.Files = native.Names{Linux: []string{"libairspyhf-fd-absent.so"}, Windows: []string{"airspyhf-fd-absent.dll"}, Darwin: []string{"libairspyhf-fd-absent.dylib"}}
	if _, err := Open(Options{LibPath: testtmp.Dir(t)}); !errors.Is(err, driver.ErrUnavailable) || !strings.Contains(err.Error(), "libairspyhf") {
		t.Fatalf("Open: %v", err)
	}
	if _, err := List(""); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("List: %v", err)
	}
}

// The Debian build of libairspyhf calls sincos without depending on libm: without the preload it does not load.
func TestLibSpecPreloadsLibm_Regression2026(t *testing.T) {
	if got := libSpec.Preload.ForOS("linux"); len(got) != 1 || got[0] != "libm.so.6" {
		t.Fatalf("preload on Linux = %v", got)
	}
}
