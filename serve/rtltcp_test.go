package serve

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/rtltcp"
	"github.com/jmceara/fd-sdr/share"
)

func start(t *testing.T, s *RTLTCP) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return ln.Addr().String()
}

func loop() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} }

func blk(f driver.Format, samples []byte) *driver.Block {
	return &driver.Block{Format: f, Samples: samples, Rate: 2048000}
}

func publishUntil(h *share.Hub, dev string, b func() *driver.Block, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		default:
			h.Publish(dev, b())
			time.Sleep(time.Millisecond)
		}
	}
}

func TestRTLTCP_GreetingAndStream(t *testing.T) {
	h := share.NewHub()
	s := &RTLTCP{Hub: h, Device: "rtl0", Allow: loop(), ReadOnly: true}
	addr := start(t, s)
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	g := make([]byte, rtltcp.GreetingBytes)
	if _, err := io.ReadFull(c, g); err != nil {
		t.Fatal(err)
	}
	gr, err := rtltcp.ParseGreeting(g)
	if err != nil || gr.Tuner != rtltcp.TunerR820T {
		t.Fatalf("%+v %v", gr, err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go publishUntil(h, "rtl0", func() *driver.Block { return blk(driver.FormatCU8, []byte{1, 2, 3, 4}) }, stop)
	d := make([]byte, 4)
	if _, err := io.ReadFull(c, d); err != nil || d[0] != 1 || d[3] != 4 {
		t.Fatalf("%v %v", d, err)
	}
	// commands are ignored in read-only mode
	cmd := rtltcp.EncodeCommand(rtltcp.CmdFrequency, 100000000)
	c.Write(cmd[:])
	deadline := time.Now().Add(3 * time.Second)
	for s.Stats().IgnoredCmds == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s.Stats().IgnoredCmds != 1 {
		t.Fatal("command not counted as ignored")
	}
}

func TestRTLTCP_RefusesUnlistedAndExtraClients(t *testing.T) {
	h := share.NewHub()
	s := &RTLTCP{Hub: h, Device: "rtl0", Allow: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}
	addr := start(t, s)
	c, _ := net.Dial("tcp", addr)
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if n, _ := c.Read(make([]byte, 12)); n != 0 {
		t.Fatal("unlisted client got a greeting")
	}
	c.Close()

	s2 := &RTLTCP{Hub: h, Device: "rtl0", Allow: loop(), MaxClients: 1}
	addr2 := start(t, s2)
	c1, _ := net.Dial("tcp", addr2)
	defer c1.Close()
	c1.SetDeadline(time.Now().Add(3 * time.Second))
	io.ReadFull(c1, make([]byte, 12))
	c2, _ := net.Dial("tcp", addr2)
	defer c2.Close()
	c2.SetDeadline(time.Now().Add(3 * time.Second))
	if n, _ := c2.Read(make([]byte, 12)); n != 0 {
		t.Fatal("second client served beyond MaxClients")
	}
}

func TestToCU8_Conversions(t *testing.T) {
	got := ToCU8(nil, blk(driver.FormatCS16, []byte{0x00, 0x80, 0xFF, 0x7F})) // -32768, 32767
	if got[0] != 0 || got[1] != 255 {
		t.Fatalf("cs16 %v", got)
	}
	f := []byte{0, 0, 0x80, 0xBF, 0, 0, 0x80, 0x3F} // -1.0, 1.0
	if got = ToCU8(nil, blk(driver.FormatCF32, f)); got[0] != 0 || got[1] != 255 {
		t.Fatalf("cf32 %v", got)
	}
}

// A client that never reads must not stop the producer, and the hub counts what it drops.
func TestRTLTCP_SlowClientDoesNotBlockProducer(t *testing.T) {
	h := share.NewHub()
	s := &RTLTCP{Hub: h, Device: "rtl0", Allow: loop(), ReadOnly: true, Queue: 2, WriteTimeout: 200 * time.Millisecond}
	addr := start(t, s)
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	for s.Stats().Clients == 0 {
		time.Sleep(time.Millisecond)
	}
	big := make([]byte, 1<<20)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 200; i++ {
			h.Publish("rtl0", blk(driver.FormatCU8, big))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("producer blocked by a slow client")
	}
}

type collect struct{ ch chan []byte }

func (c collect) Push(b *driver.Block) {
	cp := append([]byte(nil), b.Samples...)
	b.Release()
	select {
	case c.ch <- cp:
	default:
	}
}

// Our own rtl_tcp client reads the stream our server publishes.
func TestRTLTCP_OurClientReadsTheStream(t *testing.T) {
	h := share.NewHub()
	s := &RTLTCP{Hub: h, Device: "rtl0", Allow: loop(), ReadOnly: true}
	addr := start(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dev, err := rtltcp.Open(ctx, rtltcp.Options{Addr: addr, BlockBytes: 1024, NoReconnect: true})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	sink := collect{make(chan []byte, 4)}
	if err := dev.Start(ctx, sink); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	pattern := make([]byte, 1024)
	for i := range pattern {
		pattern[i] = byte(i)
	}
	go publishUntil(h, "rtl0", func() *driver.Block { return blk(driver.FormatCU8, append([]byte(nil), pattern...)) }, stop)
	select {
	case got := <-sink.ch:
		if len(got) != 1024 {
			t.Fatalf("block of %d bytes", len(got))
		}
	case <-ctx.Done():
		t.Fatal("no block reached our client")
	}
	// commands the client sends are ignored: the dongle is shared
	if err := dev.SetCenter(100000000); err != nil {
		t.Fatal(err)
	}
}
