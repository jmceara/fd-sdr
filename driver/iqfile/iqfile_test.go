package iqfile

import (
	"bytes"
	"context"
	"errors"
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/fake"
)

// vclock is virtual time: Sleep advances Now and records the wait.
type vclock struct {
	mu    sync.Mutex
	now   time.Time
	waits []time.Duration
}

func (c *vclock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *vclock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.waits = append(c.waits, d)
	c.mu.Unlock()
	return ctx.Err()
}

// collect keeps copies of every block (unbounded, test only).
type collect struct {
	mu     sync.Mutex
	blocks []driver.Block
}

func (c *collect) Push(b *driver.Block) {
	cp := *b
	cp.Samples = append([]byte(nil), b.Samples...)
	b.Release()
	c.mu.Lock()
	c.blocks = append(c.blocks, cp)
	c.mu.Unlock()
}

func (c *collect) all() []driver.Block {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]driver.Block(nil), c.blocks...)
}

func record(t *testing.T, path string, maxSamples int64) []byte {
	t.Helper()
	src := fake.New(fake.Config{BlockSamples: 256, MaxBlocks: 4, ToneHz: 10000})
	if err := src.SetCenter(119650000); err != nil {
		t.Fatal(err)
	}
	w, err := Create(path, Sidecar{Source: src.Info().ID})
	if err != nil {
		t.Fatal(err)
	}
	rec := NewRecorder(w, RecorderOptions{MaxSamples: maxSamples})
	if err := src.Start(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	<-rec.Full()
	_ = src.Close()
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	if rec.Dropped() != 0 || rec.Gaps() != 0 {
		t.Fatalf("dropped %d gaps %d", rec.Dropped(), rec.Gaps())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRecordThenReplay_FastAsPossible(t *testing.T) {
	path := filepath.Join(testtmp.Dir(t), "cap.cu8")
	raw := record(t, path, 600)
	if len(raw) != 1200 {
		t.Fatalf("file holds %d bytes, want 1200", len(raw))
	}
	side, err := ReadSidecar(SidecarPath(path))
	if err != nil {
		t.Fatal(err)
	}
	if side.CenterHz != 119650000 || side.Rate != 2048000 || side.Format != "cu8" || side.Samples != 600 ||
		side.Source != "fake-0" || side.CapturedAt.IsZero() {
		t.Fatalf("sidecar %+v", side)
	}

	dev, err := Open(Options{Path: path, BlockSamples: 256})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if c := dev.Capabilities(); c.FreqMinHz != 119650000 || c.SampleRates[0] != 2048000 || c.Formats[0] != driver.FormatCU8 {
		t.Fatalf("caps %+v", c)
	}
	if dev.SetCenter(119650000) != nil || dev.SetCenter(118000000) == nil || dev.SetSampleRate(1) == nil {
		t.Fatal("fixed centre/rate not enforced")
	}
	if !errors.Is(dev.SetBiasTee(true), driver.ErrUnavailable) || dev.SetBiasTee(false) != nil {
		t.Fatal("bias-tee")
	}
	var c collect
	if err := dev.Start(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	<-dev.Done()
	if dev.Err() != nil {
		t.Fatalf("Err at EOF: %v", dev.Err())
	}
	blocks := c.all()
	if len(blocks) != 3 || blocks[0].Len() != 256 || blocks[2].Len() != 88 {
		t.Fatalf("blocks %d (last %d samples)", len(blocks), blocks[len(blocks)-1].Len())
	}
	var got []byte
	for i, b := range blocks {
		if b.Seq != uint64(i) || b.Center != 119650000 || b.Rate != 2048000 || b.Format != driver.FormatCU8 {
			t.Fatalf("block %d %+v", i, b)
		}
		got = append(got, b.Samples...)
	}
	if !bytes.Equal(got, raw) {
		t.Fatal("replayed bytes differ from the recording")
	}
}

func TestReplay_RealtimePacesAtTheRecordedRate(t *testing.T) {
	dir := testtmp.Dir(t)
	path := filepath.Join(dir, "slow.cs16")
	if err := os.WriteFile(path, make([]byte, 4*350), 0o644); err != nil {
		t.Fatal(err)
	}
	side := Sidecar{CenterHz: 125000000, Rate: 1000}
	clk := &vclock{now: time.Unix(1000, 0)}
	dev, err := Open(Options{Path: path, Sidecar: &side, Realtime: true, BlockSamples: 100, clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	var c collect
	if err := dev.Start(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	<-dev.Done()
	blocks := c.all()
	if len(blocks) != 4 || blocks[3].Len() != 50 {
		t.Fatalf("%d blocks", len(blocks))
	}
	for i, b := range blocks {
		want := time.Unix(1000, 0).Add(time.Duration(i) * 100 * time.Millisecond).UnixNano()
		if b.CaptureNs != want || b.Format != driver.FormatCS16 {
			t.Fatalf("block %d at %d, want %d", i, b.CaptureNs, want)
		}
	}
	if len(clk.waits) != 3 {
		t.Fatalf("waits %v", clk.waits)
	}
	for _, w := range clk.waits {
		if w != 100*time.Millisecond {
			t.Fatalf("waits %v", clk.waits)
		}
	}
}

func TestReplay_LoopRestartsUntilClosed(t *testing.T) {
	path := filepath.Join(testtmp.Dir(t), "loop.cf32")
	if err := os.WriteFile(path, make([]byte, 8*10+3), 0o644); err != nil { // 10 samples + a torn one
		t.Fatal(err)
	}
	if err := WriteSidecar(SidecarPath(path), Sidecar{CenterHz: 1, Rate: 8000, Format: "cf32"}); err != nil {
		t.Fatal(err)
	}
	dev, err := Open(Options{Path: path, Loop: true, BlockSamples: 4})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	var once sync.Once
	sink := sinkFunc(func(b *driver.Block) {
		if b.Len() == 0 || b.Len() > 4 {
			t.Errorf("block of %d samples", b.Len())
		}
		b.Release()
		if dev.Passes() >= 3 {
			once.Do(func() { close(ready) })
		}
	})
	if err := dev.Start(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	<-ready
	if err := dev.Close(); err != nil {
		t.Fatal(err)
	}
	if dev.Err() != nil {
		t.Fatal(dev.Err())
	}
}

type sinkFunc func(*driver.Block)

func (f sinkFunc) Push(b *driver.Block) { f(b) }

func TestReplay_EmptyLoopIsAnError(t *testing.T) {
	path := filepath.Join(testtmp.Dir(t), "empty.cu8")
	if err := os.WriteFile(path, []byte{7}, 0o644); err != nil {
		t.Fatal(err)
	}
	dev, err := Open(Options{Path: path, Loop: true, Sidecar: &Sidecar{CenterHz: 1, Rate: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if err := dev.Start(context.Background(), sinkFunc(func(b *driver.Block) { b.Release() })); err != nil {
		t.Fatal(err)
	}
	<-dev.Done()
	if !errors.Is(dev.Err(), driver.ErrLost) {
		t.Fatalf("Err %v", dev.Err())
	}
}

func TestOpen_SidecarChecks(t *testing.T) {
	dir := testtmp.Dir(t)
	path := filepath.Join(dir, "a.cu8")
	if err := os.WriteFile(path, make([]byte, 4), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Path: path}); err == nil {
		t.Fatal("missing sidecar accepted")
	}
	if err := WriteSidecar(SidecarPath(path), Sidecar{CenterHz: 1, Rate: 1, Format: "cs16"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Path: path}); err == nil {
		t.Fatal("extension/sidecar format mismatch accepted")
	}
	if err := os.WriteFile(SidecarPath(path), []byte(`{"center_hz":1,"rate":0,"format":"cu8"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Path: path}); err == nil {
		t.Fatal("zero rate accepted")
	}
	if _, err := Open(Options{Path: filepath.Join(dir, "none.cu8"), Sidecar: &Sidecar{CenterHz: 1, Rate: 1}}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("missing file: %v", err)
	}
	if _, err := ParseFormat("wav"); err == nil {
		t.Fatal("wav accepted")
	}
	if SidecarPath("x/cap.cu8") != "x/cap.json" {
		t.Fatal(SidecarPath("x/cap.cu8"))
	}
}

func TestWriter_RefusesAChangedBlock(t *testing.T) {
	w, err := Create(filepath.Join(testtmp.Dir(t), "w.cu8"), Sidecar{})
	if err != nil {
		t.Fatal(err)
	}
	b := &driver.Block{Format: driver.FormatCU8, Samples: make([]byte, 8), Center: 10, Rate: 20}
	if n, err := w.Write(b, 3); err != nil || n != 3 {
		t.Fatalf("limited write %d %v", n, err)
	}
	b.Center = 11
	if _, err := w.Write(b, -1); !errors.Is(err, ErrMismatch) {
		t.Fatalf("retuned block: %v", err)
	}
	b.Center, b.Format = 10, driver.FormatCS16
	if _, err := w.Write(b, -1); !errors.Is(err, ErrMismatch) {
		t.Fatalf("format change: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(filepath.Join(testtmp.Dir(t), "w.cu8"), Sidecar{Format: "cf32"}); err == nil {
		t.Fatal("extension/format mismatch accepted")
	}
}
