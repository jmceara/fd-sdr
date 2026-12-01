//go:build hw

package soapy

// Hardware test: needs SoapySDR 0.8 with a module and a free device, e.g.
// SoapyRTLSDR on the Pi 4:
//
//	cd fd-sdr && FD_SOAPY_ARGS=driver=rtlsdr go test -tags hw -run HW -v ./driver/soapy/
//
// FD_SOAPY_LIB overrides the library path; FD_SOAPY_ARGS selects the device
// (also "driver=remote,remote=tcp://host:55132" for SoapyRemote).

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
	firstNs, lastNs, steadyBytes atomic.Int64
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

func TestHW_Read10s(t *testing.T) {
	infos, err := List(os.Getenv("FD_SOAPY_LIB"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("devices %+v", infos)
	d, err := Open(Options{LibPath: os.Getenv("FD_SOAPY_LIB"), Args: os.Getenv("FD_SOAPY_ARGS")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	t.Logf("caps %+v", d.Capabilities())
	if err := d.SetCenter(125000000); err != nil {
		t.Fatal(err)
	}
	_ = d.SetGain(driver.GainSpec{Mode: driver.GainAuto})
	s := &countSink{last: -1}
	if err := d.Start(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Second)
	_ = d.Close()
	msps := s.msps(4)
	t.Logf("%.3f MS/s, %d blocks, gaps %d, overflows %d, err %v", msps, s.blocks.Load(), s.gaps.Load(), d.Overflows(), d.Err())
	if s.gaps.Load() != 0 || d.Overflows() != 0 {
		t.Fatal("samples lost")
	}
}

// TestHW_BiasTeeOnOffReadBack writes the module's bias-tee setting on and off
// and reads it back. Opt-in (FD_HW_BIASTEE=1): run it only on a unit whose
// antenna port may be powered. Leaves the bias off.
func TestHW_BiasTeeOnOffReadBack(t *testing.T) {
	if os.Getenv("FD_HW_BIASTEE") != "1" {
		t.Skip("set FD_HW_BIASTEE=1 on a unit whose antenna port may be powered")
	}
	d, err := Open(Options{LibPath: os.Getenv("FD_SOAPY_LIB"), Args: os.Getenv("FD_SOAPY_ARGS")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	defer func() { _ = d.SetBiasTee(false) }()
	if !d.Capabilities().BiasTee {
		t.Skip("module has no bias-tee setting")
	}
	for _, on := range []bool{true, false} {
		if err := d.SetBiasTee(on); err != nil {
			t.Fatal(err)
		}
		got, err := d.BiasTee()
		t.Logf("set %v -> module reads %v (%v)", on, got, err)
		if err != nil || got != on {
			t.Fatalf("read back %v, %v; want %v", got, err, on)
		}
	}
}
