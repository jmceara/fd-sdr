package driver_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
	"git.jonis.com.br/jmaurin/fd-sdr/driver/fake"
)

func TestFormatBytesPerSample(t *testing.T) {
	cases := map[driver.Format]int{driver.FormatCU8: 2, driver.FormatCS16: 4, driver.FormatCF32: 8, 0: 0}
	for f, want := range cases {
		if got := f.BytesPerSample(); got != want {
			t.Errorf("%v: got %d want %d", f, got, want)
		}
	}
	if driver.FormatCS16.String() != "cs16" {
		t.Errorf("unexpected name %q", driver.FormatCS16.String())
	}
}

func TestUnavailableMatchesSentinel(t *testing.T) {
	err := driver.Unavailable("librtlsdr not found")
	if !errors.Is(err, driver.ErrUnavailable) {
		t.Fatal("Unavailable must match ErrUnavailable")
	}
	if errors.Is(err, driver.ErrBusy) || errors.Is(driver.ErrLost, driver.ErrBusy) || errors.Is(driver.ErrNotFound, driver.ErrLost) {
		t.Fatal("sentinels must be distinct")
	}
}

func TestPoolReuseResetsAndCountsDrops(t *testing.T) {
	p := driver.NewPool(64)
	b := p.Get()
	if len(b.Samples) != 64 {
		t.Fatalf("len %d", len(b.Samples))
	}
	b.Seq, b.Retuned, b.Format = 9, true, driver.FormatCU8
	if b.Len() != 32 {
		t.Fatalf("Len %d", b.Len())
	}
	b.Release()
	b2 := p.Get()
	if b2.Seq != 0 || b2.Retuned || len(b2.Samples) != 64 {
		t.Fatalf("block not reset: %+v", b2)
	}
	p.Drop(b2)
	if p.Dropped() != 1 {
		t.Fatalf("dropped %d", p.Dropped())
	}
	(&driver.Block{}).Release() // no pool: no-op, must not panic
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

func TestFakeDeviceEmitsDeterministicBlocks(t *testing.T) {
	run := func() []driver.Block {
		d := fake.New(fake.Config{BlockSamples: 256, ToneHz: 10000, MaxBlocks: 3})
		var dev driver.Device = d
		if err := dev.SetCenter(121500000); err != nil {
			t.Fatal(err)
		}
		c := &collect{}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dev.Start(ctx, c); err != nil {
			t.Fatal(err)
		}
		if err := dev.Start(ctx, c); !errors.Is(err, driver.ErrBusy) {
			t.Fatalf("second Start: %v", err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			c.mu.Lock()
			n := len(c.blocks)
			c.mu.Unlock()
			if n == 3 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if err := dev.Close(); err != nil {
			t.Fatal(err)
		}
		return c.blocks
	}
	a, b := run(), run()
	if len(a) != 3 || len(b) != 3 {
		t.Fatalf("blocks %d/%d", len(a), len(b))
	}
	if !a[0].Retuned || a[1].Retuned {
		t.Error("only the first block after SetCenter is Retuned")
	}
	if a[0].Center != 121500000 || a[2].Seq != 2 || a[0].Len() != 256 {
		t.Errorf("unexpected block metadata: %+v", a[0])
	}
	for i := range a {
		if string(a[i].Samples) != string(b[i].Samples) {
			t.Fatalf("block %d differs between runs", i)
		}
	}
}

func TestFakeDeviceStopsOnContextCancel(t *testing.T) {
	d := fake.New(fake.Config{BlockSamples: 64, Realtime: true})
	ctx, cancel := context.WithCancel(context.Background())
	if err := d.Start(ctx, &collect{}); err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan struct{})
	go func() { _ = d.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not return after cancel")
	}
}
