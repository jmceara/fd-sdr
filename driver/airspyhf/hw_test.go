//go:build hw

package airspyhf

// Hardware test: needs a free Airspy HF+ and libairspyhf.
//
//	cd fd-sdr && go test -tags hw -run HW -v -timeout 20m ./driver/airspyhf/
//
// FD_AIRSPYHF_LIB overrides the library path, FD_AIRSPYHF_SERIAL picks a unit (hex), FD_HW_SECONDS the time per
// rate (default 10).

import (
	"context"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

type countSink struct {
	gaps, firstNs, lastNs, steady atomic.Int64
	last                          int64 // library thread only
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
		c.steady.Add(int64(b.Len()))
	}
	c.lastNs.Store(now)
	b.Release()
}

func TestHW_ReadEachRate(t *testing.T) {
	seconds := 10
	if v, err := strconv.Atoi(os.Getenv("FD_HW_SECONDS")); err == nil && v > 0 {
		seconds = v
	}
	o := Options{LibPath: os.Getenv("FD_AIRSPYHF_LIB"), Serial: os.Getenv("FD_AIRSPYHF_SERIAL")}
	probe, err := Open(o)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	caps := probe.Capabilities()
	t.Logf("unit %+v firmware %q stored %d ppb bias-tee %v rates %v",
		probe.Info(), probe.Firmware(), probe.StoredPPB(), caps.BiasTee, caps.SampleRates)
	_ = probe.Close()
	for _, r := range caps.SampleRates {
		o.Rate = r
		d, err := Open(o)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.SetCenter(8_942_000); err != nil {
			t.Fatal(err)
		}
		if err := d.SetGain(driver.GainSpec{Mode: driver.GainAuto}); err != nil {
			t.Fatal(err)
		}
		s := &countSink{last: -1}
		if err := d.Start(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(seconds) * time.Second)
		_ = d.Close()
		span := float64(s.lastNs.Load()-s.firstNs.Load()) / 1e9
		t.Logf("%d S/s: %.1f kS/s measured, gaps %d, library dropped %d, err %v",
			r, float64(s.steady.Load())/span/1e3, s.gaps.Load(), d.LibraryDropped(), d.Err())
		if s.gaps.Load() != 0 || d.LibraryDropped() != 0 || d.Err() != nil {
			t.Errorf("%d S/s lost samples", r)
		}
	}
}
