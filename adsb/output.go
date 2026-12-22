package adsb

import (
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Message formats other programs read. Both carry the 48-bit count of the
// 12 MHz clock at the end of the 56th bit of the message (the same distance
// from the preamble in short and long messages, which is what multilateration
// needs).

const (
	beastEscape = 0x1A
	timeMask    = 1<<48 - 1
	timeOffset  = preambleTicks + shortBits*bitTicks
)

// Encoder appends one frame in some format to dst.
type Encoder func(dst []byte, f *Frame) []byte

// AppendBeast appends the frame in the Mode-S Beast binary format: 0x1A, the
// type ('1' Mode A/C, '2' short, '3' long), the time in 6 bytes, the signal
// amplitude in one (255 = full scale) and the message. Every 0x1A after the
// type is sent twice.
func AppendBeast(dst []byte, f *Frame) []byte {
	kind := byte('3')
	switch f.Len {
	case 2:
		kind = '1'
	case 7:
		kind = '2'
	}
	dst = append(dst, beastEscape, kind)
	put := func(b byte) {
		if b == beastEscape {
			dst = append(dst, b)
		}
		dst = append(dst, b)
	}
	t := (f.Tick + timeOffset) & timeMask
	for shift := 40; shift >= 0; shift -= 8 {
		put(byte(t >> shift))
	}
	put(byte(max(1, min(255, math.Round(math.Sqrt(f.Signal)*255)))))
	for _, b := range f.Bytes() {
		put(b)
	}
	return dst
}

// AppendAVR appends the frame as text: *8D4840D6…;
func AppendAVR(dst []byte, f *Frame) []byte {
	return append(appendHex(append(dst, '*'), f.Bytes()), ";\n"...)
}

// AppendAVRTime appends the frame as text with its time: @0000012345678D4840D6…;
func AppendAVRTime(dst []byte, f *Frame) []byte {
	var t [6]byte
	for i := range t {
		t[i] = byte((f.Tick + timeOffset) & timeMask >> (40 - 8*i))
	}
	return append(appendHex(appendHex(append(dst, '@'), t[:]), f.Bytes()), ";\n"...)
}

func appendHex(dst, b []byte) []byte {
	const digits = "0123456789ABCDEF"
	for _, v := range b {
		dst = append(dst, digits[v>>4], digits[v&15])
	}
	return dst
}

// Filter chooses frames.
type Filter struct {
	TrustedOnly   bool // see Frame.Trusted
	SquittersOnly bool // DF17 and DF18
	NoFixed       bool // no corrected messages
	// Addresses, when not empty, are the only aircraft that pass. Mode A/C
	// replies have no address and never do.
	Addresses []uint32
}

// ParseAddresses reads 24-bit addresses in hexadecimal, separated by commas or
// spaces.
func ParseAddresses(s string) ([]uint32, error) {
	var out []uint32
	for _, v := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		n, err := strconv.ParseUint(v, 16, 24)
		if err != nil || len(v) != 6 {
			return nil, fmt.Errorf("adsb: address %q: want six hexadecimal digits", v)
		}
		out = append(out, uint32(n))
	}
	return out, nil
}

// Pass reports whether f goes through.
func (o Filter) Pass(f *Frame) bool {
	return !(o.TrustedOnly && !f.Trusted() ||
		o.SquittersOnly && f.DF != DFSquitter && f.DF != DFNonTransponder ||
		o.NoFixed && f.Fixed > 0 ||
		len(o.Addresses) > 0 && (f.DF == DFModeAC || !slices.Contains(o.Addresses, f.Addr)))
}

const (
	flushEvery = 50 * time.Millisecond
	// clientQueue flushes may wait for a slow client (about 13 s) before it is
	// disconnected; it never delays the others.
	clientQueue = 256
	writeLimit  = 10 * time.Second
)

// Server sends every published frame to all TCP clients of a listener.
type Server struct {
	encode Encoder
	filter Filter
	l      net.Listener
	wg     sync.WaitGroup
	stop   chan struct{}

	mu      sync.Mutex
	closed  bool
	pending []byte
	clients map[*client]struct{}
}

type client struct {
	conn net.Conn
	out  chan []byte
}

// NewServer accepts clients on l until Close, which also closes l.
func NewServer(l net.Listener, encode Encoder, filter Filter) *Server {
	s := &Server{encode: encode, filter: filter, l: l, stop: make(chan struct{}), clients: map[*client]struct{}{}}
	s.wg.Add(2)
	go s.accept()
	go s.flushLoop()
	return s
}

// Addr is the address clients connect to.
func (s *Server) Addr() net.Addr { return s.l.Addr() }

// Clients is how many are connected.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

// Publish queues one frame. It never waits for a client.
func (s *Server) Publish(f *Frame) {
	if !s.filter.Pass(f) {
		return
	}
	s.mu.Lock()
	if len(s.clients) > 0 {
		s.pending = s.encode(s.pending, f)
	}
	s.mu.Unlock()
}

// Close disconnects everyone and waits for the goroutines.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.stop)
	err := s.l.Close()
	for c := range s.clients {
		s.dropLocked(c)
	}
	s.mu.Unlock()
	s.wg.Wait()
	return err
}

// dropLocked forgets a client and ends its goroutines.
func (s *Server) dropLocked(c *client) {
	if _, ok := s.clients[c]; !ok {
		return
	}
	delete(s.clients, c)
	close(c.out)
	_ = c.conn.Close()
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		conn, err := s.l.Accept()
		if err != nil {
			select {
			case <-s.stop:
				return
			case <-time.After(100 * time.Millisecond): // out of descriptors
				continue
			}
		}
		c := &client{conn: conn, out: make(chan []byte, clientQueue)}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.clients[c] = struct{}{}
		s.wg.Add(2)
		s.mu.Unlock()
		go s.write(c)
		go s.discard(c)
	}
}

func (s *Server) drop(c *client) {
	s.mu.Lock()
	s.dropLocked(c)
	s.mu.Unlock()
}

func (s *Server) write(c *client) {
	defer s.wg.Done()
	for b := range c.out {
		_ = c.conn.SetWriteDeadline(time.Now().Add(writeLimit))
		if _, err := c.conn.Write(b); err != nil {
			s.drop(c)
			return
		}
	}
}

// discard reads what a client sends (settings of real Beast receivers), which
// also notices when it leaves.
func (s *Server) discard(c *client) {
	defer s.wg.Done()
	var buf [256]byte
	for {
		if _, err := c.conn.Read(buf[:]); err != nil {
			s.drop(c)
			return
		}
	}
}

func (s *Server) flushLoop() {
	defer s.wg.Done()
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.flush()
		}
	}
}

func (s *Server) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return
	}
	b := s.pending // shared by the clients, not touched again
	s.pending = make([]byte, 0, len(b)+len(b)/4)
	for c := range s.clients {
		select {
		case c.out <- b:
		default:
			s.dropLocked(c)
		}
	}
}
