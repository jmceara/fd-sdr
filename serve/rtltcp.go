package serve

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/rtltcp"
	"github.com/jmceara/fd-sdr/share"
)

// RTLTCP serves one device of a hub with the public rtl_tcp protocol: a 12-byte
// greeting, then unsigned 8-bit IQ; the client sends 5-byte commands.
type RTLTCP struct {
	Hub    *share.Hub
	Device string // the hub device name to publish
	Tuner  uint32 // tuner type in the greeting (rtltcp.TunerR820T when zero)
	Gains  uint32 // gain count in the greeting (29 when zero)
	Allow  []netip.Prefix
	// MaxClients bounds the connections; 0 means 2.
	MaxClients int
	// ReadOnly ignores every command (the default, because the dongle is shared). When false,
	// OnCommand is called for each command and decides.
	ReadOnly  bool
	OnCommand func(code byte, param uint32)
	// WriteTimeout closes a client that does not take data this long; 0 means 5 s.
	WriteTimeout time.Duration
	// Queue is the per-client block queue; 0 means 16.
	Queue int

	clients atomic.Int32
	ignored atomic.Uint64
	dropped atomic.Uint64
	sent    atomic.Uint64
}

// Stats is a snapshot of the server's counters.
type Stats struct {
	Clients      int
	IgnoredCmds  uint64
	DroppedBlock uint64
	BytesSent    uint64
}

// Stats returns the counters.
func (s *RTLTCP) Stats() Stats {
	return Stats{int(s.clients.Load()), s.ignored.Load(), s.dropped.Load(), s.sent.Load()}
}

// Serve accepts clients on ln until ctx ends, then closes ln and the clients.
func (s *RTLTCP) Serve(ctx context.Context, ln net.Listener) error {
	var wg sync.WaitGroup
	go func() { <-ctx.Done(); ln.Close() }()
	max := s.MaxClients
	if max <= 0 {
		max = 2
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			wg.Wait()
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if !allowed(s.Allow, c.RemoteAddr()) || int(s.clients.Load()) >= max {
			c.Close()
			continue
		}
		s.clients.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer s.clients.Add(-1)
			s.handle(ctx, c)
		}()
	}
}

func allowed(allow []netip.Prefix, a net.Addr) bool {
	if len(allow) == 0 {
		return false // nothing allowed unless the host says so
	}
	ta, ok := a.(*net.TCPAddr)
	if !ok {
		return false
	}
	ip, ok := netip.AddrFromSlice(ta.IP)
	if !ok {
		return false
	}
	ip = ip.Unmap()
	for _, p := range allow {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *RTLTCP) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	tuner, gains := s.Tuner, s.Gains
	if tuner == 0 {
		tuner = rtltcp.TunerR820T
	}
	if gains == 0 {
		gains = 29
	}
	g := rtltcp.Greeting{Tuner: tuner, GainCount: gains}.Encode()
	if _, err := c.Write(g[:]); err != nil {
		return
	}
	q := s.Queue
	if q <= 0 {
		q = 16
	}
	sub := s.Hub.Subscribe(s.Device, q)
	defer func() { s.dropped.Add(sub.Dropped()); sub.Close() }()

	go func() { // commands; the loop ends with the connection
		defer cancel()
		buf := make([]byte, rtltcp.CommandBytes)
		for {
			if _, err := io.ReadFull(c, buf); err != nil {
				return
			}
			code, param, _ := rtltcp.DecodeCommand(buf)
			if s.ReadOnly || s.OnCommand == nil {
				s.ignored.Add(1)
				continue
			}
			s.OnCommand(code, param)
		}
	}()

	wt := s.WriteTimeout
	if wt <= 0 {
		wt = 5 * time.Second
	}
	var out []byte
	for {
		select {
		case <-cctx.Done():
			return
		case b, ok := <-sub.Blocks():
			if !ok {
				return
			}
			out = ToCU8(out[:0], b)
			b.Release()
			c.SetWriteDeadline(time.Now().Add(wt))
			n, err := c.Write(out)
			s.sent.Add(uint64(n))
			if err != nil {
				return
			}
		}
	}
}

// ToCU8 appends the block's samples to dst as unsigned 8-bit interleaved IQ.
func ToCU8(dst []byte, b *driver.Block) []byte {
	switch b.Format {
	case driver.FormatCU8:
		return append(dst, b.Samples...)
	case driver.FormatCS16:
		for i := 0; i+1 < len(b.Samples); i += 2 {
			v := int16(binary.LittleEndian.Uint16(b.Samples[i:]))
			dst = append(dst, byte(int(v>>8)+128))
		}
	case driver.FormatCF32:
		for i := 0; i+3 < len(b.Samples); i += 4 {
			f := math.Float32frombits(binary.LittleEndian.Uint32(b.Samples[i:]))
			v := math.Round(float64(f)*127.5 + 127.5)
			if v < 0 {
				v = 0
			} else if v > 255 {
				v = 255
			}
			dst = append(dst, byte(v))
		}
	}
	return dst
}

// Listener is what the servers accept connections from (a net.Listener).
type Listener = net.Listener

// ErrNotListening is returned by Listen helpers when no address is given.
var ErrNotListening = errors.New("serve: no listen address")

// Listen opens the TCP listener for a configured address ("" is an error: the servers are off by default).
func Listen(addr string) (Listener, error) {
	if addr == "" {
		return nil, ErrNotListening
	}
	return net.Listen("tcp", addr)
}
