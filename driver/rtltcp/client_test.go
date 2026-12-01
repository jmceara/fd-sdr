package rtltcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

// fakeServer is one rtl_tcp server connection over net.Pipe: it sends the
// greeting, records every command and streams whatever the test writes.
type fakeServer struct {
	conn net.Conn
	cmds chan [2]uint32
}

func (s *fakeServer) send(t *testing.T, b []byte) {
	t.Helper()
	if _, err := s.conn.Write(b); err != nil {
		t.Fatalf("server write: %v", err)
	}
}

// expect reads the next n commands and compares them.
func (s *fakeServer) expect(t *testing.T, want ...[2]uint32) {
	t.Helper()
	for i, w := range want {
		select {
		case got := <-s.cmds:
			if got != w {
				t.Fatalf("command %d = 0x%02x %d, want 0x%02x %d", i, got[0], got[1], w[0], w[1])
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("command %d (0x%02x) never arrived", i, w[0])
		}
	}
}

// dialer hands out one fakeServer per Dial; fail makes the next dials fail.
type dialer struct {
	mu      sync.Mutex
	greet   Greeting
	badHead bool
	fails   int
	servers chan *fakeServer
	dials   int
}

func newDialer() *dialer {
	return &dialer{greet: Greeting{Tuner: TunerR820T, GainCount: 29}, servers: make(chan *fakeServer, 8)}
}

func (d *dialer) Dial(ctx context.Context, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.dials++
	if d.fails > 0 {
		d.fails--
		d.mu.Unlock()
		return nil, errors.New("connection refused")
	}
	g, bad := d.greet, d.badHead
	d.mu.Unlock()
	cli, srv := net.Pipe()
	fs := &fakeServer{conn: srv, cmds: make(chan [2]uint32, 64)}
	go func() {
		head := g.Encode()
		if bad {
			copy(head[:4], "SPYS")
		}
		if _, err := srv.Write(head[:]); err != nil {
			return
		}
		var c [CommandBytes]byte
		for {
			if _, err := io.ReadFull(srv, c[:]); err != nil {
				return
			}
			code, p, _ := DecodeCommand(c[:])
			fs.cmds <- [2]uint32{uint32(code), p}
		}
	}()
	d.servers <- fs
	return cli, nil
}

func (d *dialer) next(t *testing.T) *fakeServer {
	t.Helper()
	select {
	case s := <-d.servers:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no connection")
	}
	return nil
}

// fakeClock records the waits and never sleeps; block makes Sleep wait for ctx.
type fakeClock struct {
	mu      sync.Mutex
	waits   []time.Duration
	block   bool
	entered chan struct{}
}

func (c *fakeClock) Now() time.Time { return time.Unix(0, 0) }

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.waits = append(c.waits, d)
	block := c.block
	c.mu.Unlock()
	if block {
		if c.entered != nil {
			c.entered <- struct{}{}
		}
		<-ctx.Done()
	}
	return ctx.Err()
}

type chanSink struct{ ch chan *driver.Block }

func (s chanSink) Push(b *driver.Block) {
	select {
	case s.ch <- b:
	default:
		b.Release()
	}
}

func (s chanSink) next(t *testing.T) *driver.Block {
	t.Helper()
	select {
	case b := <-s.ch:
		return b
	case <-time.After(5 * time.Second):
		t.Fatal("no block")
	}
	return nil
}

// neg is the two's-complement u32 of -v, as signed parameters travel.
func neg(v int32) uint32 { return uint32(-v) }

func cmd(code byte, p uint32) [2]uint32 { return [2]uint32{uint32(code), p} }

func open(t *testing.T, d *dialer, o Options) (*Device, *fakeServer) {
	t.Helper()
	o.Addr = "rtl_tcp://radio.example:1234"
	o.Dial = d.Dial
	o.BlockBytes = 8
	if o.clock == nil {
		o.clock = &fakeClock{}
	}
	var dev *Device
	var err error
	done := make(chan struct{})
	go func() { dev, err = Open(context.Background(), o); close(done) }()
	srv := d.next(t)
	srv.expect(t, cmd(CmdSampleRate, DefaultRate))
	<-done
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })
	return dev, srv
}

func TestGreetingAndCommandBytes(t *testing.T) {
	g, err := ParseGreeting([]byte{'R', 'T', 'L', '0', 0, 0, 0, 5, 0, 0, 0, 29})
	if err != nil || g.Tuner != TunerR820T || g.GainCount != 29 {
		t.Fatalf("%+v %v", g, err)
	}
	if _, err := ParseGreeting([]byte("SPYS00000000")); !errors.Is(err, ErrGreeting) {
		t.Fatalf("bad magic: %v", err)
	}
	if b := g.Encode(); !bytes.Equal(b[:], []byte{'R', 'T', 'L', '0', 0, 0, 0, 5, 0, 0, 0, 29}) {
		t.Fatalf("encode %v", b)
	}
	cases := []struct {
		code byte
		p    uint32
		want [5]byte
	}{
		{CmdFrequency, 137100000, [5]byte{0x01, 0x08, 0x2b, 0xfa, 0xe0}},
		{CmdSampleRate, 2048000, [5]byte{0x02, 0x00, 0x1f, 0x40, 0x00}},
		{CmdGain, neg(10), [5]byte{0x04, 0xff, 0xff, 0xff, 0xf6}},
		{CmdFreqCorrection, neg(1), [5]byte{0x05, 0xff, 0xff, 0xff, 0xff}},
		{CmdBiasTee, 1, [5]byte{0x0e, 0, 0, 0, 1}},
	}
	for _, c := range cases {
		if got := EncodeCommand(c.code, c.p); got != c.want {
			t.Errorf("0x%02x: %v want %v", c.code, got, c.want)
		}
	}
	if TunerName(TunerR828D) != "R828D" || TunerName(9) != "tuner type 9" {
		t.Fatal("tuner names")
	}
}

func TestParseAddr(t *testing.T) {
	ok := map[string]string{
		"rtl_tcp://10.0.0.5:1234": "10.0.0.5:1234",
		"radio.example":           "radio.example:1234",
		"radio.example:7373":      "radio.example:7373",
		"rtl_tcp://[::1]:1234/":   "[::1]:1234",
		"::1":                     "[::1]:1234",
	}
	for in, want := range ok {
		if got, err := ParseAddr(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "host:", "a:b:c"} {
		if _, err := ParseAddr(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestClient_CommandsAndBlocks(t *testing.T) {
	d := newDialer()
	dev, srv := open(t, d, Options{})
	if inf := dev.Info(); inf.ID != "rtltcp-radio.example:1234" || inf.Tuner != "R820T" {
		t.Fatalf("info %+v", inf)
	}
	if c := dev.Capabilities(); c.FreqMinHz != 500000 || c.FreqMaxHz != 1766000000 || len(c.GainsDB) != 0 {
		t.Fatalf("caps %+v", c)
	}

	errc := make(chan error, 8)
	go func() {
		errc <- dev.SetCenter(125000000)
		errc <- dev.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 29.7})
		errc <- dev.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: 12})
		errc <- dev.SetGain(driver.GainSpec{Mode: driver.GainAuto})
		errc <- dev.SetPPM(-3)
		errc <- dev.SetBiasTee(true)
		errc <- dev.SetRTLAGC(true)
		errc <- dev.SetDirectSampling(2)
	}()
	srv.expect(t,
		cmd(CmdFrequency, 125000000),
		cmd(CmdGainMode, 1), cmd(CmdGain, 297),
		cmd(CmdGainMode, 1), cmd(CmdGainIndex, 12),
		cmd(CmdGainMode, 0),
		cmd(CmdFreqCorrection, neg(3)),
		cmd(CmdBiasTee, 1), cmd(CmdRTLAGC, 1), cmd(CmdDirectSampling, 2))
	for range 8 {
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
	}
	if err := dev.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: 29}); err == nil {
		t.Fatal("index beyond the gain count accepted")
	}
	if err := dev.SetGain(driver.GainSpec{Mode: driver.GainStages}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("stages: %v", err)
	}
	if err := dev.SetSampleRate(500000); err == nil {
		t.Fatal("rate in the hole accepted")
	}

	sink := chanSink{make(chan *driver.Block, 16)}
	if err := dev.Start(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	if err := dev.Start(context.Background(), sink); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("second Start: %v", err)
	}
	srv.send(t, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	b0, b1 := sink.next(t), sink.next(t)
	if !bytes.Equal(b0.Samples, []byte{1, 2, 3, 4, 5, 6, 7, 8}) || b0.Seq != 0 || !b0.Retuned ||
		b0.Center != 125000000 || b0.Rate != DefaultRate || b0.Format != driver.FormatCU8 || b0.Len() != 4 {
		t.Fatalf("block 0 %+v", b0)
	}
	if b1.Seq != 1 || b1.Retuned {
		t.Fatalf("block 1 %+v", b1)
	}
	b0.Release()
	b1.Release()

	go func() { errc <- dev.SetCenter(118100000) }()
	srv.expect(t, cmd(CmdFrequency, 118100000))
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	srv.send(t, make([]byte, 8))
	if b := sink.next(t); !b.Retuned || b.Center != 118100000 {
		t.Fatalf("after retune %+v", b)
	}
}

func TestClient_ReconnectsAndReplaysSettings(t *testing.T) {
	d := newDialer()
	clk := &fakeClock{}
	dev, srv := open(t, d, Options{clock: clk, seed: 3})
	errc := make(chan error, 3)
	go func() {
		errc <- dev.SetCenter(119650000)
		errc <- dev.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 40})
		errc <- dev.SetPPM(2)
	}()
	srv.expect(t, cmd(CmdFrequency, 119650000), cmd(CmdGainMode, 1), cmd(CmdGain, 400), cmd(CmdFreqCorrection, 2))
	sink := chanSink{make(chan *driver.Block, 16)}
	if err := dev.Start(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	srv.send(t, make([]byte, 8))
	sink.next(t).Release()

	d.mu.Lock()
	d.fails = 2 // two refused dials before the server comes back
	d.mu.Unlock()
	_ = srv.conn.Close() // link drops

	srv2 := d.next(t)
	srv2.expect(t, cmd(CmdSampleRate, DefaultRate), cmd(CmdFreqCorrection, 2),
		cmd(CmdGainMode, 1), cmd(CmdGain, 400), cmd(CmdFrequency, 119650000))
	srv2.send(t, make([]byte, 8))
	b := sink.next(t)
	if b.Seq != 2 || !b.Retuned || b.Center != 119650000 {
		t.Fatalf("first block after reconnect %+v", b)
	}
	if dev.Reconnects() != 1 {
		t.Fatalf("reconnects %d", dev.Reconnects())
	}
	clk.mu.Lock()
	waits := append([]time.Duration(nil), clk.waits...)
	clk.mu.Unlock()
	if len(waits) != 3 || waits[0] < 800*time.Millisecond || waits[0] > 1200*time.Millisecond ||
		waits[1] < 1600*time.Millisecond || waits[2] < 3200*time.Millisecond {
		t.Fatalf("back-off waits %v", waits)
	}
	if dev.Err() != nil {
		t.Fatalf("Err %v while reconnected", dev.Err())
	}
}

func TestClient_NoReconnectEndsWithErrLost(t *testing.T) {
	d := newDialer()
	dev, srv := open(t, d, Options{NoReconnect: true})
	if err := dev.Start(context.Background(), chanSink{make(chan *driver.Block, 4)}); err != nil {
		t.Fatal(err)
	}
	_ = srv.conn.Close()
	<-dev.Done()
	if !errors.Is(dev.Err(), driver.ErrLost) {
		t.Fatalf("Err %v", dev.Err())
	}
}

func TestClient_SilentServerTimesOut(t *testing.T) {
	d := newDialer()
	dev, _ := open(t, d, Options{NoReconnect: true, ReadTimeout: 20 * time.Millisecond})
	if err := dev.Start(context.Background(), chanSink{make(chan *driver.Block, 4)}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-dev.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("read timeout never fired")
	}
	if !errors.Is(dev.Err(), driver.ErrLost) {
		t.Fatalf("Err %v", dev.Err())
	}
}

func TestClient_CloseDuringBackoffReturns(t *testing.T) {
	d := newDialer()
	clk := &fakeClock{block: true, entered: make(chan struct{}, 1)}
	dev, srv := open(t, d, Options{clock: clk})
	if err := dev.Start(context.Background(), chanSink{make(chan *driver.Block, 4)}); err != nil {
		t.Fatal(err)
	}
	_ = srv.conn.Close()
	<-clk.entered
	// Settings changed while the link is down are kept for the replay.
	if err := dev.SetCenter(121500000); err != nil {
		t.Fatalf("SetCenter while reconnecting: %v", err)
	}
	if err := dev.Close(); err != nil {
		t.Fatal(err)
	}
	if dev.Err() != nil {
		t.Fatalf("Close is not a loss: %v", dev.Err())
	}
	if err := dev.SetCenter(1); err == nil {
		t.Fatal("command after Close accepted")
	}
}

func TestOpen_RefusesANonRTLTCPPeer(t *testing.T) {
	d := newDialer()
	d.badHead = true
	_, err := Open(context.Background(), Options{Addr: "x", Dial: d.Dial})
	if !errors.Is(err, ErrGreeting) {
		t.Fatalf("got %v", err)
	}
	d2 := newDialer()
	d2.fails = 1
	if _, err := Open(context.Background(), Options{Addr: "x", Dial: d2.Dial}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("unreachable: %v", err)
	}
}
