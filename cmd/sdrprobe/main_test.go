package main

import (
	"encoding/binary"
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"math"
	"strings"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

func TestCounter_GapsSlipsAndDrops(t *testing.T) {
	pool := driver.NewPool(4)
	c := &counter{ch: make(chan *driver.Block, 2), testMode: true, prev: -1, lastSeq: -1}
	push := func(seq uint64, data []byte, retuned bool) {
		b := pool.Get()
		copy(b.Samples, data)
		b.Seq, b.Retuned = seq, retuned
		c.Push(b)
	}
	push(0, []byte{1, 2, 3, 4}, false)
	push(2, []byte{5, 6, 8, 9}, false) // one block missing, one counter slip
	push(3, []byte{0, 0, 0, 0}, true)  // channel full: dropped
	close(c.ch)
	c.consume()
	if c.blocks.Load() != 2 || c.gaps.Load() != 1 || c.slips.Load() != 1 || c.drops.Load() != 1 {
		t.Fatalf("blocks=%d gaps=%d slips=%d drops=%d", c.blocks.Load(), c.gaps.Load(), c.slips.Load(), c.drops.Load())
	}
}

func TestParseGainAndFormat(t *testing.T) {
	if g, _ := parseGain("auto"); g.Mode != driver.GainAuto {
		t.Fatal("auto")
	}
	if g, _ := parseGain("idx:12"); g.Mode != driver.GainIndex || g.Index != 12 {
		t.Fatal("idx")
	}
	if g, _ := parseGain("29.7"); g.Mode != driver.GainDB || g.DB != 29.7 {
		t.Fatal("dB")
	}
	if _, err := parseGain("loud"); err == nil {
		t.Fatal("bad gain accepted")
	}
	if f, _ := parseFormat("cf32"); f != driver.FormatCF32 {
		t.Fatal("cf32")
	}
	if _, err := parseFormat("cu8"); err == nil {
		t.Fatal("cu8 accepted for -format")
	}
}

func TestProbe_UnknownDriver(t *testing.T) {
	if err := probe(options{driver: "nope"}); err == nil {
		t.Fatal("unknown driver accepted")
	}
}

func TestProcessCPU_Monotonic(t *testing.T) {
	a := processCPU()
	x := 0
	for i := 0; i < 1e6; i++ {
		x += i
	}
	_ = x
	if processCPU() < a {
		t.Fatal("CPU time went backwards")
	}
}

func TestSpectrum_ToneStandsAboveFloor(t *testing.T) {
	const rate, n, toneHz = 1024000, 1024, 100000.0
	pool := driver.NewPool(n * 4 * 8)
	b := pool.Get()
	for i := 0; i < len(b.Samples)/4; i++ {
		ph := 2 * math.Pi * toneHz * float64(i) / rate
		binary.LittleEndian.PutUint16(b.Samples[4*i:], uint16(int16(8000*math.Cos(ph))))
		binary.LittleEndian.PutUint16(b.Samples[4*i+2:], uint16(int16(8000*math.Sin(ph))))
	}
	b.Format, b.Center, b.Rate = driver.FormatCS16, 119650000, rate
	s := newSpectrum(n)
	s.add(b)
	if s.frames != 8 {
		t.Fatalf("frames %d", s.frames)
	}
	got := s.read(119650000, rate, []int64{119750000, 119550000, 125000000}, 5000)
	if !got[0].inBand || got[0].avgDB-got[0].floorDB < 60 {
		t.Fatalf("tone %+v", got[0])
	}
	if got[1].avgDB-got[1].floorDB > 20 {
		t.Fatalf("mirror frequency shows the tone: %+v", got[1])
	}
	if got[2].inBand {
		t.Fatal("125 MHz is outside a 1.024 MS/s capture at 119.65")
	}
	if f, err := parseFreqs("119.55, 128.25"); err != nil || len(f) != 2 || f[0] != 119550000 || f[1] != 128250000 {
		t.Fatalf("parseFreqs %v %v", f, err)
	}
	if _, err := parseFreqs("x"); err == nil {
		t.Fatal("bad frequency accepted")
	}
}

func TestDoctorPrintsAReportAndNeverPanicsWithoutLibraries(t *testing.T) {
	var b strings.Builder
	code := doctor(&b, testtmp.Dir(t), false, false) // a folder with no library in it
	if code != 0 && code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(b.String(), "SDR diagnostic") || !strings.Contains(b.String(), "Nothing was installed or changed") {
		t.Fatal(b.String())
	}
	b.Reset()
	if doctor(&b, "", true, true); !strings.Contains(b.String(), `"items"`) {
		t.Fatal(b.String())
	}
}
