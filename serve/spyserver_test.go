package serve

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/spyserver"
	"github.com/jmceara/fd-sdr/share"
)

func startSpy(t *testing.T, s *SpyServer) string {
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

// Our own SpyServer client connects, sees the rate and centre, and reads IQ.
func TestSpyServer_OurClientReadsTheStream(t *testing.T) {
	h := share.NewHub()
	s := &SpyServer{Hub: h, Device: "rtl0", Allow: loop(), FirstBlockWait: 5 * time.Second}
	addr := startSpy(t, s)
	stop := make(chan struct{})
	defer close(stop)
	go publishUntil(h, "rtl0", func() *driver.Block {
		return &driver.Block{Format: driver.FormatCU8, Samples: make([]byte, 4096), Rate: 2048000, Center: 100_000_000}
	}, stop)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dev, err := spyserver.Open(ctx, spyserver.Options{Addr: addr, NoReconnect: true})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	sink := collect{make(chan []byte, 4)}
	if err := dev.Start(ctx, sink); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-sink.ch:
		if len(got) == 0 {
			t.Fatal("empty block")
		}
	case <-ctx.Done():
		t.Fatal("no IQ reached the SpyServer client")
	}
}

func TestSpyServer_RefusesUnlisted(t *testing.T) {
	s := &SpyServer{Hub: share.NewHub(), Device: "rtl0"} // empty allow list: nobody
	addr := startSpy(t, s)
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if n, _ := c.Read(make([]byte, 8)); n != 0 {
		t.Fatal("unlisted client served")
	}
}
