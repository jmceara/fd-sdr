package serve

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/share"
)

// Wire facts of SpyServer protocol 2.0.x (the same ones the client driver uses).
const (
	spyVersion      uint32 = 2<<24 | 0<<16 | 1700
	spyHeaderBytes         = 20
	spyDeviceInfo   uint32 = 0
	spyClientSync   uint32 = 1
	spyPong         uint32 = 2
	spyIQUint8      uint32 = 100
	spyCmdHello     uint32 = 0
	spyCmdSetting   uint32 = 2
	spyCmdPing      uint32 = 3
	spySetStreaming uint32 = 1
	spyFmtUint8     uint32 = 1
	spyMaxCmdBody          = 1 << 16
)

// SpyServer serves one device of a hub with the SpyServer protocol, streaming
// unsigned 8-bit IQ at the rate the dongle runs. Control is refused: the client sees
// the receiver, its centre and its rate, and cannot change them. The decimation
// the real server offers is not provided; the device information announces none.
type SpyServer struct {
	Hub    *share.Hub
	Device string
	Type   uint32 // receiver type in the information (3, RTL-SDR, when zero)
	Serial uint32
	// MinFreqHz and MaxFreqHz are announced to the client (24 MHz and 1.766 GHz when zero).
	MinFreqHz, MaxFreqHz uint32
	Allow                []netip.Prefix
	MaxClients           int // 0 means 2
	WriteTimeout         time.Duration
	Queue                int
	// FirstBlockWait is how long a new client waits for the first block, which tells the rate
	// and centre; 0 means 5 s.
	FirstBlockWait time.Duration

	clients atomic.Int32
	ignored atomic.Uint64
	dropped atomic.Uint64
	sent    atomic.Uint64
}

// Stats returns the counters.
func (s *SpyServer) Stats() Stats {
	return Stats{int(s.clients.Load()), s.ignored.Load(), s.dropped.Load(), s.sent.Load()}
}

// Serve accepts clients on ln until ctx ends.
func (s *SpyServer) Serve(ctx context.Context, ln net.Listener) error {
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

func spyMsg(kind, seq uint32, body []byte) []byte {
	b := make([]byte, spyHeaderBytes, spyHeaderBytes+len(body))
	le := binary.LittleEndian
	le.PutUint32(b[0:], spyVersion)
	le.PutUint32(b[4:], kind)
	le.PutUint32(b[12:], seq)
	le.PutUint32(b[16:], uint32(len(body)))
	return append(b, body...)
}

func (s *SpyServer) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	q := s.Queue
	if q <= 0 {
		q = 16
	}
	sub := s.Hub.Subscribe(s.Device, q)
	defer func() { s.dropped.Add(sub.Dropped()); sub.Close() }()

	streaming := make(chan struct{})
	var once sync.Once
	helloSeen := make(chan struct{})
	var helloOnce sync.Once
	pong := make(chan struct{}, 4)
	go func() { // commands
		defer cancel()
		hdr := make([]byte, 8)
		for {
			if _, err := io.ReadFull(c, hdr); err != nil {
				return
			}
			kind := binary.LittleEndian.Uint32(hdr)
			n := binary.LittleEndian.Uint32(hdr[4:])
			if n > spyMaxCmdBody {
				return
			}
			body := make([]byte, n)
			if _, err := io.ReadFull(c, body); err != nil {
				return
			}
			switch kind {
			case spyCmdHello:
				helloOnce.Do(func() { close(helloSeen) })
			case spyCmdPing:
				select {
				case pong <- struct{}{}:
				default:
				}
			case spyCmdSetting:
				if len(body) >= 8 && binary.LittleEndian.Uint32(body) == spySetStreaming && binary.LittleEndian.Uint32(body[4:]) == 1 {
					once.Do(func() { close(streaming) })
				} else {
					s.ignored.Add(1)
				}
			default:
				s.ignored.Add(1)
			}
		}
	}()

	select {
	case <-helloSeen:
	case <-cctx.Done():
		return
	case <-time.After(10 * time.Second):
		return
	}
	// The first block tells the rate and the centre the client will see.
	wait := s.FirstBlockWait
	if wait <= 0 {
		wait = 5 * time.Second
	}
	var first []byte
	var rate, center uint32
	select {
	case b, ok := <-sub.Blocks():
		if !ok {
			return
		}
		rate, center = uint32(b.Rate), uint32(b.Center)
		first = ToCU8(nil, b)
		b.Release()
	case <-cctx.Done():
		return
	case <-time.After(wait):
		return
	}
	wt := s.WriteTimeout
	if wt <= 0 {
		wt = 5 * time.Second
	}
	write := func(b []byte) bool {
		c.SetWriteDeadline(time.Now().Add(wt))
		n, err := c.Write(b)
		s.sent.Add(uint64(n))
		return err == nil
	}
	typ := s.Type
	if typ == 0 {
		typ = 3
	}
	lo, hi := s.MinFreqHz, s.MaxFreqHz
	if lo == 0 {
		lo = 24_000_000
	}
	if hi == 0 {
		hi = 1_766_000_000
	}
	info := make([]byte, 48)
	for i, v := range []uint32{typ, s.Serial, rate, rate, 0, 0, 0, lo, hi, 8, 0, spyFmtUint8} {
		binary.LittleEndian.PutUint32(info[4*i:], v)
	}
	sync := make([]byte, 36) // CanControl 0: the client cannot retune
	for i, v := range []uint32{0, 0, center, center, center, lo, hi} {
		binary.LittleEndian.PutUint32(sync[4*i:], v)
	}
	var seq uint32
	if !write(spyMsg(spyDeviceInfo, seq, info)) || !write(spyMsg(spyClientSync, seq, sync)) {
		return
	}
	select {
	case <-streaming:
	case <-cctx.Done():
		return
	case <-time.After(30 * time.Second):
		return
	}
	for {
		seq++
		if !write(spyMsg(spyIQUint8, seq, first)) {
			return
		}
		select {
		case <-pong:
			if !write(spyMsg(spyPong, seq, nil)) {
				return
			}
		default:
		}
		select {
		case <-cctx.Done():
			return
		case b, ok := <-sub.Blocks():
			if !ok {
				return
			}
			first = ToCU8(first[:0], b)
			b.Release()
		}
	}
}
