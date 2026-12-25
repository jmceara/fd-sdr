package registry

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/fake"
	"github.com/jmceara/fd-sdr/driver/remote"
)

// rtlTCPServer answers one connection on net.Pipe like an rtl_tcp server: the greeting, then
// it reads the commands and, with stream, sends zero samples until the client goes away.
func rtlTCPServer(t *testing.T, stream bool) func(ctx context.Context, addr string) (net.Conn, error) {
	t.Helper()
	var dialled atomic.Value
	return func(_ context.Context, addr string) (net.Conn, error) {
		dialled.Store(addr)
		cli, srv := net.Pipe()
		t.Cleanup(func() { _ = srv.Close() })
		go func() {
			var g [12]byte
			copy(g[:], "RTL0")
			binary.BigEndian.PutUint32(g[4:], 5) // R820T
			binary.BigEndian.PutUint32(g[8:], 29)
			if _, err := srv.Write(g[:]); err != nil {
				return
			}
			if stream {
				go func() { _, _ = io.Copy(io.Discard, srv) }()
				buf := make([]byte, 4096)
				for {
					if _, err := srv.Write(buf); err != nil {
						return
					}
				}
			}
			_, _ = io.Copy(io.Discard, srv)
		}()
		return cli, nil
	}
}

func TestRegistry_OpensRTLTCPByURL(t *testing.T) {
	dev, err := Default().Open(context.Background(), "rtl_tcp://192.0.2.20", OpenOptions{Dial: rtlTCPServer(t, false)})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if inf := dev.Info(); inf.Driver != "rtltcp" || inf.ID != "rtltcp-192.0.2.20:1234" || inf.Tuner == "" {
		t.Fatalf("info %+v", inf)
	}
}

func TestRegistry_SchemesAndUnknown(t *testing.T) {
	r := Default()
	if got := strings.Join(r.Schemes(), ","); got != "kiwisdr,rtl_tcp,sdrpp,soapy,spyserver" {
		t.Fatalf("schemes %s", got)
	}
	if _, err := NewRegistry().Open(context.Background(), "rtl_tcp://h", OpenOptions{}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("empty registry: %v", err)
	}
	if _, err := r.Open(context.Background(), "nonsense", OpenOptions{}); !errors.Is(err, remote.ErrAddress) {
		t.Fatalf("bad address: %v", err)
	}
}

// A driver error that quotes the address never shows its password.
func TestRegistry_MasksDriverErrors(t *testing.T) {
	r := NewRegistry()
	var got remote.URL
	r.Register(remote.SchemeSoapy, func(_ context.Context, u remote.URL, _ OpenOptions) (driver.Device, error) {
		got = u
		return nil, errors.New("SoapySDRDevice_make(" + u.SoapyArgs() + "): connection refused")
	})
	_, err := r.Open(context.Background(), "soapy://remote=op:pw123@h", OpenOptions{})
	if err == nil || strings.Contains(err.Error(), "pw123") || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("got %v", err)
	}
	if got.Password != "pw123" {
		t.Fatal("the driver must still receive the password")
	}
}

// stepClock advances by step on every reading: the probe's measurement without real time.
type stepClock struct {
	ns   atomic.Int64
	step time.Duration
}

func (c *stepClock) now() time.Time { return time.Unix(0, c.ns.Add(int64(c.step))) }

func fakeRegistry(blocks int) *Registry {
	r := NewRegistry()
	r.Register(remote.SchemeRTLTCP, func(context.Context, remote.URL, OpenOptions) (driver.Device, error) {
		return fake.New(fake.Config{ID: "fake-remote", BlockSamples: 16384, MaxBlocks: blocks}), nil
	})
	return r
}

func TestProbe_MeasuresTheLink(t *testing.T) {
	// 16384 cu8 samples = 32768 bytes per block. One block every 8 ms = 32.8 Mbit/s: the stream fits.
	c := &stepClock{step: 8 * time.Millisecond}
	rep, err := fakeRegistry(0).Probe(context.Background(), "rtl_tcp://op:pw@h", ProbeOptions{Measure: time.Second, Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Rate != 2_048_000 || rep.Format != driver.FormatCU8 || rep.SpanHz != 2_048_000 || rep.Driver != "rtltcp" {
		t.Fatalf("report %+v", rep)
	}
	if !rep.Measured || !rep.Sustains || rep.MeasuredMbps < 32 || rep.MeasuredMbps > 33.5 {
		t.Fatalf("measure %+v", rep)
	}
	if strings.Contains(rep.URL, "pw") {
		t.Fatalf("url %s", rep.URL)
	}
	// One block every 16 ms: half the stream arrives.
	c = &stepClock{step: 16 * time.Millisecond}
	rep, err = fakeRegistry(0).Probe(context.Background(), "rtl_tcp://h", ProbeOptions{Measure: time.Second, Now: c.now})
	if err != nil || !rep.Measured || rep.Sustains || rep.MeasuredMbps > 17 {
		t.Fatalf("slow link %+v %v", rep, err)
	}
}

func TestProbe_StreamThatStopsEarly(t *testing.T) {
	c := &stepClock{step: 8 * time.Millisecond}
	rep, err := fakeRegistry(5).Probe(context.Background(), "rtl_tcp://h", ProbeOptions{Measure: time.Hour, Now: c.now})
	if err != nil || !rep.Measured || rep.MeasuredMbps == 0 {
		t.Fatalf("got %+v %v", rep, err)
	}
	rep, err = fakeRegistry(0).Probe(context.Background(), "rtl_tcp://h", ProbeOptions{})
	if err != nil || rep.Measured {
		t.Fatalf("no measurement asked: %+v %v", rep, err)
	}
}

func TestProbe_RTLTCPOverPipe(t *testing.T) {
	c := &stepClock{step: time.Millisecond}
	rep, err := Default().Probe(context.Background(), "rtl_tcp://192.0.2.20:1234",
		ProbeOptions{OpenOptions: OpenOptions{Dial: rtlTCPServer(t, true)}, Measure: 50 * time.Millisecond, Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Info.Tuner == "" || !rep.Caps.PPM || !rep.Measured {
		t.Fatalf("report %+v", rep)
	}
}

// sdrppServer answers one connection like an SDR++ server: the sample rate, then it reads what the client sends.
func sdrppServer(t *testing.T) func(ctx context.Context, addr string) (net.Conn, error) {
	t.Helper()
	return func(context.Context, string) (net.Conn, error) {
		cli, srv := net.Pipe()
		t.Cleanup(func() { _ = srv.Close() })
		go func() {
			var p [20]byte // packet type 0, size 20, command 0x80, 1.2e6 as float64
			binary.LittleEndian.PutUint32(p[4:], 20)
			binary.LittleEndian.PutUint32(p[8:], 0x80)
			binary.LittleEndian.PutUint64(p[12:], math.Float64bits(1_200_000))
			if _, err := srv.Write(p[:]); err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, srv)
		}()
		return cli, nil
	}
}

func TestRegistry_OpensSDRPPByURL(t *testing.T) {
	dev, err := Default().Open(context.Background(), "sdrpp://192.0.2.40", OpenOptions{Dial: sdrppServer(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if inf := dev.Info(); inf.Driver != "sdrpp" || inf.ID != "sdrpp-192.0.2.40:5259" {
		t.Fatalf("info %+v", inf)
	}
	if c := dev.Capabilities(); len(c.SampleRates) != 1 || c.SampleRates[0] != 1_200_000 {
		t.Fatalf("caps %+v", c)
	}
}
