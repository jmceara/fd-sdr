package airspy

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
	mu       sync.Mutex
	calls    []string
	serials  []uint64
	openRC   int32
	firmware string
	rates    []uint32
	closes   int
	bias     bool // GPIO level the mock board reports
	noGPIO   bool // library without airspy_gpio_read

	// stream: transfers are fed through onTransfer from a "library thread".
	transfers [][]byte
	xfers     []*transfer
	dropped   []uint64
	streaming atomic.Bool
	unplug    bool // stop streaming on its own after the transfers
	stopped   chan struct{}
	fed       chan struct{}
}

func newMock(fw string, serials ...uint64) *mockLib {
	return &mockLib{serials: serials, firmware: fw, rates: []uint32{6000000, 3000000},
		stopped: make(chan struct{}), fed: make(chan struct{})}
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

func (m *mockLib) listDevices() ([]uint64, int32) { m.rec("list"); return m.serials, 0 }
func (m *mockLib) openSN(s uint64) (handle, int32) {
	m.rec("open %X", s)
	if m.openRC != 0 {
		return 0, m.openRC
	}
	return 7, 0
}
func (m *mockLib) close(handle) int32 {
	m.rec("close")
	m.mu.Lock()
	m.closes++
	m.mu.Unlock()
	return 0
}
func (m *mockLib) sampleRates(handle) ([]uint32, int32) {
	m.rec("rates")
	return m.rates, 0
}
func (m *mockLib) setSampleRate(_ handle, r uint32) int32 { m.rec("rate %d", r); return 0 }
func (m *mockLib) setSampleType(_ handle, t int32) int32  { m.rec("type %d", t); return 0 }
func (m *mockLib) boardID(handle) (uint8, int32)          { m.rec("board"); return 0, 0 }
func (m *mockLib) boardName(uint8) string                 { return "AIRSPY" }
func (m *mockLib) version(handle) (string, int32)         { m.rec("version"); return m.firmware, 0 }
func (m *mockLib) setFreq(_ handle, hz uint32) int32      { m.rec("freq %d", hz); return 0 }
func (m *mockLib) setLNAGain(_ handle, v uint8) int32     { m.rec("lna %d", v); return 0 }
func (m *mockLib) setMixerGain(_ handle, v uint8) int32   { m.rec("mixer %d", v); return 0 }
func (m *mockLib) setVGAGain(_ handle, v uint8) int32     { m.rec("vga %d", v); return 0 }
func (m *mockLib) setLNAAGC(_ handle, on bool) int32      { m.rec("lnaagc %v", on); return 0 }
func (m *mockLib) setMixerAGC(_ handle, on bool) int32    { m.rec("mixeragc %v", on); return 0 }
func (m *mockLib) setLinearityGain(_ handle, v uint8) int32 {
	m.rec("linearity %d", v)
	return 0
}
func (m *mockLib) setSensitivityGain(_ handle, v uint8) int32 {
	m.rec("sensitivity %d", v)
	return 0
}
func (m *mockLib) setRFBias(_ handle, on bool) int32 {
	m.rec("bias %v", on)
	m.mu.Lock()
	m.bias = on
	m.mu.Unlock()
	return 0
}
func (m *mockLib) rfBias(handle) (bool, int32) {
	if m.noGPIO {
		return false, rcUnsupported
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bias, 0
}
func (m *mockLib) setPacking(_ handle, on bool) int32 { m.rec("packing %v", on); return 0 }
func (m *mockLib) isStreaming(handle) bool            { return m.streaming.Load() }

// transfer builds an airspy_transfer_t in Go memory (64-bit layout).
type transfer [48]byte

func (m *mockLib) startRx(_ handle, id uintptr) int32 {
	m.rec("start")
	m.streaming.Store(true)
	go func() { // the library's consumer thread
		for i, data := range m.transfers {
			t := new(transfer)
			m.xfers = append(m.xfers, t) // keep it on the heap: only its uintptr travels
			binary.LittleEndian.PutUint64(t[transferCtxOff:], uint64(id))
			binary.LittleEndian.PutUint64(t[transferSamples:], uint64(uintptr(unsafe.Pointer(&data[0]))))
			binary.LittleEndian.PutUint32(t[transferCountOff:], uint32(len(data)/4))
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

func (m *mockLib) stopRx(handle) int32 {
	m.rec("stop")
	<-m.fed // airspy_stop_rx joins the threads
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

func (c *collect) n() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.blocks) }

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

const miniFW = "AirSpy MINI v1.0.0-rc10-6-g4008185 2020-05-08"

func TestOpen_SequenceModelRatesPacking(t *testing.T) {
	m := newMock(miniFW, 0x1234, 0xABCD)
	d, err := openWith(m, Options{Serial: "000000000000ABCD", BiasTee: true})
	if err != nil {
		t.Fatal(err)
	}
	hasSeq(t, m.log(), "list", "open ABCD", "bias true", "board", "version", "rates", "type 2", "rate 3000000", "packing true")
	inf := d.Info()
	if inf.Name != "Airspy Mini" || inf.ID != "airspy-000000000000ABCD" || !d.Packing() {
		t.Fatalf("info %+v packing %v", inf, d.Packing())
	}
	c := d.Capabilities()
	if len(c.SampleRates) != 2 || c.SampleRates[0] != 3000000 || c.Formats[0] != driver.FormatCS16 ||
		len(c.GainStages) != 3 || c.GainStages[0].MaxDB != 14 || c.FreqMaxHz != 1700000000 {
		t.Fatalf("caps %+v", c)
	}
}

func TestBiasTee_SwitchAndReadBack(t *testing.T) {
	m := newMock(miniFW, 1)
	d, err := openWith(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !d.Capabilities().BiasTee || d.Capabilities().BiasTeeLocked {
		t.Fatalf("caps %+v", d.Capabilities())
	}
	for _, on := range []bool{true, false} {
		if err := d.SetBiasTee(on); err != nil {
			t.Fatal(err)
		}
		if got, err := d.BiasTee(); err != nil || got != on {
			t.Fatalf("read back %v, %v; want %v", got, err, on)
		}
	}
	m.noGPIO = true
	if _, err := d.BiasTee(); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("no airspy_gpio_read: %v", err)
	}
	_ = d.Close()
	if _, err := d.BiasTee(); err == nil {
		t.Fatal("read after Close")
	}
}

func TestOpen_ModelsFormatsAndOldFirmware(t *testing.T) {
	m := newMock("AirSpy NOS v1.0.0-rc5-0-g", 1)
	m.rates = []uint32{10000000, 2500000}
	d, err := openWith(m, Options{Format: driver.FormatCF32, Rate: 10000000})
	if err != nil {
		t.Fatal(err)
	}
	if d.Info().Name != "Airspy R0/R2" || d.Packing() {
		t.Fatalf("R2 on rc5: %+v packing %v", d.Info(), d.Packing())
	}
	for _, c := range m.log() {
		if strings.HasPrefix(c, "packing") {
			t.Fatal("packing called on firmware rc5")
		}
	}
	hasSeq(t, m.log(), "type 0", "rate 10000000")
	if d.Capabilities().Formats[0] != driver.FormatCF32 {
		t.Fatal("preferred format not first")
	}
	u, _ := openWith(newMock("HackRF??", 1), Options{})
	if !strings.HasPrefix(u.Info().Name, "Unrecognized") || u.Capabilities().FreqMaxHz != 1750000000 {
		t.Fatalf("unrecognized: %+v", u.Info())
	}
	if _, err := openWith(newMock(miniFW, 1), Options{Rate: 10000000}); err == nil {
		t.Fatal("a rate the Mini does not list was accepted")
	}
}

func TestOpen_ErrorsMapped(t *testing.T) {
	m := newMock(miniFW, 5)
	m.openRC = rcNotFound
	if _, err := openWith(m, Options{}); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("listed but not openable: %v", err)
	}
	m2 := newMock(miniFW, 5)
	m2.openRC = rcNotFound
	if _, err := openWith(m2, Options{Serial: "9"}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("unknown serial: %v", err)
	}
	if _, err := openWith(newMock(miniFW), Options{}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("no unit: %v", err)
	}
	m3 := newMock(miniFW, 5)
	m3.openRC = rcLibUSB
	if _, err := openWith(m3, Options{}); !errors.Is(err, driver.ErrLost) {
		t.Fatalf("libusb: %v", err)
	}
	if _, err := openWith(newMock(miniFW, 1), Options{Serial: "xyz"}); err == nil {
		t.Fatal("non-hex serial accepted")
	}
	if !strings.Contains(codeErr("x", rcStreamingStopped).Error(), "STREAMING_STOPPED") {
		t.Fatal("code name missing")
	}
}

func TestSetGain_AutoPresetStages(t *testing.T) {
	m := newMock(miniFW, 1)
	d, _ := openWith(m, Options{})
	m.reset()
	_ = d.SetGain(driver.GainSpec{Mode: driver.GainAuto})
	_ = d.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: 15})
	_ = d.SetGain(driver.GainSpec{Mode: driver.GainStages, Stages: map[string]float64{StageLNA: 10, StageVGA: 12}})
	want := "lnaagc true,mixeragc true,linearity 15,lnaagc false,mixeragc false,lna 10,mixer 0,vga 12"
	if got := strings.Join(m.log(), ","); got != want {
		t.Fatalf("calls %s\nwant  %s", got, want)
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainStages, Stages: map[string]float64{StageLNA: 15}}); err == nil {
		t.Fatal("LNA 15 accepted (library clamps at 14)")
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: 22}); err == nil {
		t.Fatal("preset 22 accepted")
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 20}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("dB gain: %v", err)
	}
	s, _ := openWith(newMock(miniFW, 1), Options{Preset: "sensitivity"})
	ms := s.lib.(*mockLib)
	ms.reset()
	_ = s.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: 3})
	if got := strings.Join(ms.log(), ","); got != "sensitivity 3" {
		t.Fatalf("sensitivity preset: %s", got)
	}
}

func TestSetPPM_CorrectsTheTunedFrequency(t *testing.T) {
	m := newMock(miniFW, 1)
	d, _ := openWith(m, Options{})
	_ = d.SetCenter(125000000)
	m.reset()
	if err := d.SetPPM(10); err != nil {
		t.Fatal(err)
	}
	if got := m.log(); len(got) != 1 || got[0] != "freq 125001250" {
		t.Fatalf("calls %v", got)
	}
}

func cs16(n int, first byte) []byte {
	b := make([]byte, n*4)
	for i := range b {
		b[i] = first + byte(i)
	}
	return b
}

func TestStream_TransfersBlocksDropsRetuneAndClose(t *testing.T) {
	m := newMock(miniFW, 1)
	m.transfers = [][]byte{cs16(256, 1), cs16(384, 2)}
	m.dropped = []uint64{0, 100}
	d, err := openWith(m, Options{BlockBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	_ = d.SetCenter(118000000)
	c := &collect{}
	if err := d.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), c); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("second Start: %v", err)
	}
	<-m.fed
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	// 256 samples = 1 block of 1024 bytes; 384 samples = 1024 + 512 bytes.
	if c.n() != 3 {
		t.Fatalf("%d blocks", c.n())
	}
	b := c.blocks
	if b[0].Seq != 0 || b[1].Seq != 2 || b[2].Seq != 3 {
		t.Fatalf("library drop must leave a seq gap: %d %d %d", b[0].Seq, b[1].Seq, b[2].Seq)
	}
	if b[0].Format != driver.FormatCS16 || b[0].Rate != 3000000 || b[0].Center != 118000000 || b[2].Len() != 128 {
		t.Fatalf("metadata %+v", b[0])
	}
	if d.LibraryDropped() != 100 || d.Err() != nil {
		t.Fatalf("dropped %d err %v", d.LibraryDropped(), d.Err())
	}
	hasSeq(t, m.log(), "start", "stop", "close")
	if err := d.Close(); err != nil || m.closes != 1 {
		t.Fatalf("second Close: %v closes=%d", err, m.closes)
	}
	if err := d.SetCenter(100000000); !errors.Is(err, errClosed) {
		t.Fatalf("setter after Close: %v", err)
	}
	for i := range streams {
		if streams[i].Load() != nil {
			t.Fatal("slot not released")
		}
	}
}

func TestStream_LibraryStoppingOnItsOwnIsLost(t *testing.T) {
	m := newMock(miniFW, 1)
	m.transfers = [][]byte{cs16(16, 0)}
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
	m := newMock(miniFW, 1)
	d, _ := openWith(m, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	_ = d.Start(ctx, &collect{})
	if err := d.SetSampleRate(6000000); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("rate while streaming: %v", err)
	}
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

func TestDeliver_DoesNotAllocate(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under -race")
	}
	m := newMock(miniFW, 1)
	d, _ := openWith(m, Options{BlockBytes: 4096})
	s := &stream{d: d, sink: releaseSink{}, pool: d.pool, rate: 3000000, format: driver.FormatCS16}
	src := cs16(2048, 0)
	s.deliver(src, 0)
	if a := testing.AllocsPerRun(200, func() { s.deliver(src, 0) }); a != 0 {
		t.Fatalf("callback path allocates %.1f per transfer", a)
	}
}

type releaseSink struct{}

func (releaseSink) Push(b *driver.Block) { b.Release() }

func TestHelpers(t *testing.T) {
	if firmwareRC(miniFW) != 10 || firmwareRC("AirSpy NOS v1.0.0-rc5") != 5 || firmwareRC("x") != -1 || firmwareRC("v1.0.0-rc") != -1 {
		t.Fatal("firmwareRC")
	}
	if cleanText("a\x01b\x7f ") != "ab" || len(cleanText(strings.Repeat("x", 300))) != maxText {
		t.Fatal("cleanText")
	}
	if tuneHz(100000000, -5) != 99999500 {
		t.Fatal("tuneHz")
	}
	infos, err := list(newMock(miniFW, 0xA1))
	if err != nil || len(infos) != 1 || infos[0].Serial != "00000000000000A1" {
		t.Fatalf("list %v %v", infos, err)
	}
}

func TestLoad_MissingLibraryIsUnavailable(t *testing.T) {
	loadMu.Lock()
	already := loaded != nil
	loadMu.Unlock()
	if already {
		t.Skip("a real libairspy is loaded in this process")
	}
	saved := libSpec
	t.Cleanup(func() { libSpec = saved })
	libSpec.Files = native.Names{Linux: []string{"libairspy-fd-absent.so"}, Windows: []string{"airspy-fd-absent.dll"}, Darwin: []string{"libairspy-fd-absent.dylib"}}
	if _, err := Open(Options{LibPath: testtmp.Dir(t)}); !errors.Is(err, driver.ErrUnavailable) || !strings.Contains(err.Error(), "libairspy") {
		t.Fatalf("Open: %v", err)
	}
	if _, err := List(""); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("List: %v", err)
	}
}
