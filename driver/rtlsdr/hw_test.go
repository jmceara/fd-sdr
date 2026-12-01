//go:build hw

package rtlsdr

// Hardware test: needs a free RTL-SDR and librtlsdr. Run on the bench:
//
//	cd fd-sdr && go test -tags hw -run HW -v ./driver/rtlsdr/
//
// FD_RTLSDR_LIB overrides the library path, FD_RTLSDR_SERIAL picks a unit.

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

// countSink keeps Push cheap (bookkeeping + hand-off), as the Sink contract
// asks: the byte-by-byte counter check runs on a consumer goroutine. Checking
// inline on the producer thread delayed the next read_sync enough to lose
// samples on a Pi 3B+ (391 slips in 10 s) — a test artefact.
type countSink struct {
	ch                       chan *driver.Block
	bytes, blocks, gaps      atomic.Int64
	sinkDrops                atomic.Int64
	lastSeq                  atomic.Int64
	counterSlips, startSlips int64 // consumer only; startSlips = inside block 0
	prev                     int   // consumer only
	// first/last arrival and the bytes after the first block: the rate is
	// measured between blocks, not over Start..Close (async Close takes ~0.3 s).
	firstNs, lastNs, steadyBytes atomic.Int64
}

func (c *countSink) Push(b *driver.Block) {
	if last := c.lastSeq.Load(); last >= 0 && int64(b.Seq) != last+1 {
		c.gaps.Add(1)
	}
	c.lastSeq.Store(int64(b.Seq))
	now := time.Now().UnixNano()
	if c.firstNs.Load() == 0 {
		c.firstNs.Store(now)
	} else {
		c.steadyBytes.Add(int64(len(b.Samples)))
	}
	c.lastNs.Store(now)
	c.bytes.Add(int64(len(b.Samples)))
	c.blocks.Add(1)
	select {
	case c.ch <- b:
	default:
		c.sinkDrops.Add(1)
		b.Release()
	}
}

func (c *countSink) consume() {
	for b := range c.ch {
		if b.Retuned {
			c.prev = -1
		} else {
			for _, v := range b.Samples {
				if c.prev >= 0 && int(v) != (c.prev+1)&0xff {
					c.counterSlips++
					if b.Seq == 0 {
						c.startSlips++
					}
				}
				c.prev = int(v)
			}
		}
		b.Release()
	}
}

func hwRead(t *testing.T, mode ReadMode) {
	d, err := Open(Options{LibPath: os.Getenv("FD_RTLSDR_LIB"), Serial: os.Getenv("FD_RTLSDR_SERIAL"), TestMode: true, Mode: mode})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	t.Logf("unit %+v forcedBias=%v caps=%+v", d.Info(), d.BiasTeeForced(), d.Capabilities())
	if err := d.SetCenter(125000000); err != nil {
		t.Fatal(err)
	}
	s := &countSink{ch: make(chan *driver.Block, 256), prev: -1}
	s.lastSeq.Store(-1)
	consumed := make(chan struct{})
	go func() { s.consume(); close(consumed) }()
	start := time.Now()
	if err := d.Start(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Second)
	_ = d.Close()
	el := time.Since(start).Seconds()
	close(s.ch)
	<-consumed
	span := float64(s.lastNs.Load()-s.firstNs.Load()) / 1e9
	msps := 0.0
	if span > 0 {
		msps = float64(s.steadyBytes.Load()) / 2 / span / 1e6
	}
	t.Logf("mode=%v: %.3f MS/s between first and last block (%.1f s run), %d blocks, seq gaps %d, sink drops %d, test-mode counter slips %d (%d in the first block), err %v",
		map[ReadMode]string{ReadAsync: "async", ReadSync: "sync"}[mode], msps, el, s.blocks.Load(), s.gaps.Load(), s.sinkDrops.Load(), s.counterSlips, s.startSlips, d.Err())
	if s.gaps.Load() != 0 || s.sinkDrops.Load() != 0 {
		t.Fatal("blocks lost")
	}
	if s.counterSlips != 0 {
		if mode == ReadSync { // known: one transfer in flight (see docs/en/drivers.md)
			t.Logf("read_sync lost samples (%d counter slips): expected, the default is ReadAsync", s.counterSlips)
		} else {
			t.Fatal("samples lost")
		}
	}
	if msps < 2.048*0.99 {
		t.Fatalf("rate %.3f MS/s below 2.048", msps)
	}
}

func TestHW_ReadSync10s(t *testing.T)  { hwRead(t, ReadSync) }
func TestHW_ReadAsync10s(t *testing.T) { hwRead(t, ReadAsync) }

// TestHW_BiasTeeOnOff switches the bias-tee on and off. librtlsdr has no read
// back: only the return codes are checked. Opt-in (FD_HW_BIASTEE=1): never on
// a unit with an antenna chain that must not be powered. Leaves the bias off.
func TestHW_BiasTeeOnOff(t *testing.T) {
	if os.Getenv("FD_HW_BIASTEE") != "1" {
		t.Skip("set FD_HW_BIASTEE=1 on a unit whose antenna port may be powered")
	}
	d, err := Open(Options{LibPath: os.Getenv("FD_RTLSDR_LIB"), Serial: os.Getenv("FD_RTLSDR_SERIAL")})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	c := d.Capabilities()
	t.Logf("caps BiasTee=%v BiasTeeLocked=%v", c.BiasTee, c.BiasTeeLocked)
	if !c.BiasTee {
		t.Skip("library has no rtlsdr_set_bias_tee")
	}
	for _, on := range []bool{true, false} {
		if err := d.SetBiasTee(on); err != nil && !(c.BiasTeeLocked && !on) {
			t.Fatalf("SetBiasTee(%v): %v", on, err)
		}
	}
}
