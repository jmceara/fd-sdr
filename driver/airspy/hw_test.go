//go:build hw

package airspy

// Hardware test: needs a free Airspy (R2 or Mini) and libairspy.
//
//	cd fd-sdr && go test -tags hw -run HW -v ./driver/airspy/
//
// FD_AIRSPY_LIB overrides the library path, FD_AIRSPY_SERIAL picks a unit (hex).

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

type countSink struct {
	bytes, blocks, gaps atomic.Int64
	last                int64
	// first/last arrival: the rate is measured between blocks, not over Start..Close.
	firstNs, lastNs, steadyBytes atomic.Int64 // library thread only
}

// msps is the sample rate between the first and the last block.
func (c *countSink) msps(bps int) float64 {
	span := float64(c.lastNs.Load()-c.firstNs.Load()) / 1e9
	if span <= 0 {
		return 0
	}
	return float64(c.steadyBytes.Load()) / float64(bps) / span / 1e6
}

func (c *countSink) Push(b *driver.Block) {
	if c.last >= 0 && int64(b.Seq) != c.last+1 {
		c.gaps.Add(1)
	}
	c.last = int64(b.Seq)
	now := time.Now().UnixNano()
	if c.firstNs.Load() == 0 {
		c.firstNs.Store(now)
	} else {
		c.steadyBytes.Add(int64(len(b.Samples)))
	}
	c.lastNs.Store(now)
	c.bytes.Add(int64(len(b.Samples)))
	c.blocks.Add(1)
	b.Release()
}

func TestHW_ReadEachRate10s(t *testing.T) {
	probe, err := Open(Options{LibPath: os.Getenv("FD_AIRSPY_LIB"), Serial: os.Getenv("FD_AIRSPY_SERIAL")})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	rates := probe.Capabilities().SampleRates
	t.Logf("unit %+v firmware %q packing %v rates %v", probe.Info(), probe.Firmware(), probe.Packing(), rates)
	_ = probe.Close()
	for _, f := range []driver.Format{driver.FormatCS16, driver.FormatCF32} {
		for _, r := range rates {
			d, err := Open(Options{LibPath: os.Getenv("FD_AIRSPY_LIB"), Serial: os.Getenv("FD_AIRSPY_SERIAL"), Rate: r, Format: f})
			if err != nil {
				t.Fatal(err)
			}
			_ = d.SetCenter(125000000)
			_ = d.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: 10})
			s := &countSink{last: -1}
			if err := d.Start(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Second)
			_ = d.Close()
			msps := s.msps(f.BytesPerSample())
			t.Logf("%v @ %d: %.3f MS/s, %d blocks, gaps %d, library dropped %d, err %v",
				f, r, msps, s.blocks.Load(), s.gaps.Load(), d.LibraryDropped(), d.Err())
			if s.gaps.Load() != 0 || d.LibraryDropped() != 0 {
				t.Errorf("%v @ %d lost samples", f, r)
			}
		}
	}
}

// TestHW_BiasTeeOnOffReadBack switches the rf bias on and off and reads the
// GPIO back. Opt-in (FD_HW_BIASTEE=1): run it only on a unit with nothing, or
// a bias-safe load, on the antenna port. Leaves the bias off.
func TestHW_BiasTeeOnOffReadBack(t *testing.T) {
	if os.Getenv("FD_HW_BIASTEE") != "1" {
		t.Skip("set FD_HW_BIASTEE=1 on a unit whose antenna port may be powered")
	}
	d, err := Open(Options{LibPath: os.Getenv("FD_AIRSPY_LIB"), Serial: os.Getenv("FD_AIRSPY_SERIAL")})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	defer func() { _ = d.SetBiasTee(false) }()
	if got, err := d.BiasTee(); err != nil || got {
		t.Fatalf("after open: bias %v, %v (want off)", got, err)
	}
	for _, on := range []bool{true, false, true, false} {
		if err := d.SetBiasTee(on); err != nil {
			t.Fatal(err)
		}
		got, err := d.BiasTee()
		t.Logf("set %v -> GPIO1[13] reads %v (%v)", on, got, err)
		if err != nil || got != on {
			t.Fatalf("read back %v, %v; want %v", got, err, on)
		}
	}
}
