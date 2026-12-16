package sdrpp

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// fakeServer is the server end of one net.Pipe connection, driven step by step by the test.
type fakeServer struct {
	t    *testing.T
	conn net.Conn
}

func (s *fakeServer) send(kind uint32, body []byte) {
	s.t.Helper()
	b := make([]byte, headerBytes+len(body))
	binary.LittleEndian.PutUint32(b[0:4], kind)
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(b)))
	copy(b[8:], body)
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := s.conn.Write(b); err != nil {
		s.t.Fatalf("server write: %v", err)
	}
}

func cmdBody(cmd uint32, arg []byte) []byte {
	b := make([]byte, commandBytes+len(arg))
	binary.LittleEndian.PutUint32(b, cmd)
	copy(b[commandBytes:], arg)
	return b
}

func (s *fakeServer) rate(r float64) {
	s.t.Helper()
	s.send(pktCommand, cmdBody(cmdSetSampleRate, f64(r)))
}
func (s *fakeServer) ack(cmd uint32) { s.t.Helper(); s.send(pktCommandAck, cmdBody(cmd, nil)) }

// expect reads one command packet from the client and checks it.
func (s *fakeServer) expect(cmd uint32, arg []byte) {
	s.t.Helper()
	_ = s.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var h [headerBytes]byte
	if _, err := io.ReadFull(s.conn, h[:]); err != nil {
		s.t.Fatalf("server read: %v", err)
	}
	body := make([]byte, binary.LittleEndian.Uint32(h[4:8])-headerBytes)
	if _, err := io.ReadFull(s.conn, body); err != nil {
		s.t.Fatalf("server read: %v", err)
	}
	if k := binary.LittleEndian.Uint32(h[0:4]); k != pktCommand {
		s.t.Fatalf("packet type %d", k)
	}
	if got := binary.LittleEndian.Uint32(body); got != cmd || string(body[commandBytes:]) != string(arg) {
		s.t.Fatalf("command 0x%02x %v, want 0x%02x %v", got, body[commandBytes:], cmd, arg)
	}
}

// baseband16 sends n int16 samples with the value pattern i → (i, -i) and the given scale.
func (s *fakeServer) baseband16(n int, scale float32) {
	s.t.Helper()
	b := make([]byte, sampleHeader+4*n)
	binary.LittleEndian.PutUint16(b[2:4], uint16(pcmInt16))
	binary.LittleEndian.PutUint32(b[4:8], math.Float32bits(scale))
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(b[sampleHeader+4*i:], uint16(int16(i%1000)))
		binary.LittleEndian.PutUint16(b[sampleHeader+4*i+2:], uint16(-int16(i%1000)))
	}
	s.send(pktBaseband, b)
}

type dialer struct {
	t       *testing.T
	servers chan *fakeServer
}

func newDialer(t *testing.T) *dialer { return &dialer{t: t, servers: make(chan *fakeServer, 4)} }

func (d *dialer) Dial(context.Context, string) (net.Conn, error) {
	cli, srv := net.Pipe()
	d.t.Cleanup(func() { _ = srv.Close() })
	d.servers <- &fakeServer{t: d.t, conn: srv}
	return cli, nil
}

func (d *dialer) next() *fakeServer {
	d.t.Helper()
	select {
	case s := <-d.servers:
		return s
	case <-time.After(5 * time.Second):
		d.t.Fatal("no connection")
	}
	return nil
}

// instant is a back-off clock that never sleeps.
type instant struct{}

func (instant) Now() time.Time { return time.Unix(0, 0) }
func (instant) Sleep(ctx context.Context, _ time.Duration) error {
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

// async runs f and returns a function that waits for its error.
func async(f func() error) func() error {
	ch := make(chan error, 1)
	go func() { ch <- f() }()
	return func() error { return <-ch }
}

// handshake answers a fresh connection: the rate, then the sample settings the client must send.
func handshake(s *fakeServer, rate float64, wire pcmType) {
	s.rate(rate)
	s.expect(cmdSetSampleType, []byte{byte(wire)})
	s.expect(cmdSetCompress, []byte{0})
}

func openDev(t *testing.T, d *dialer, o Options) (*Device, *fakeServer) {
	t.Helper()
	o.Addr, o.Dial, o.clock = "sdrpp://radio.example", d.Dial, instant{}
	var dev *Device
	wait := async(func() (err error) { dev, err = Open(context.Background(), o); return })
	s := d.next()
	handshake(s, 2_400_000, pcmInt16)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dev.Close() })
	return dev, s
}

func TestParseAddr(t *testing.T) {
	for in, want := range map[string]string{"sdrpp://h": "h:5259", "h:6000": "h:6000", "[::1]": "[::1]:5259"} {
		if got, err := ParseAddr(in); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	if _, err := ParseAddr(" "); err == nil {
		t.Error("empty accepted")
	}
}

func TestSession_TuneStreamRateChangeAndRetune(t *testing.T) {
	d := newDialer(t)
	dev, s := openDev(t, d, Options{})
	if dev.Rate() != 2_400_000 || dev.Capabilities().SampleRates[0] != 2_400_000 || dev.Info().ID != "sdrpp-radio.example:5259" {
		t.Fatalf("rate %d info %+v", dev.Rate(), dev.Info())
	}
	if dev.SetSampleRate(2_048_000) == nil || dev.SetSampleRate(2_400_000) != nil {
		t.Fatal("only the server's rate is accepted")
	}
	if !errors.Is(dev.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 20}), driver.ErrUnavailable) || dev.SetGain(driver.GainSpec{}) != nil {
		t.Fatal("gain")
	}
	// Before Start the centre waits for its acknowledgement.
	wait := async(func() error { return dev.SetCenter(118_000_000) })
	s.expect(cmdSetFrequency, f64(118_000_000))
	s.ack(cmdSetFrequency)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	sink := chanSink{ch: make(chan *driver.Block, 16)}
	wait = async(func() error { return dev.Start(context.Background(), sink) })
	s.expect(cmdStart, nil)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	// One packet larger than a block is cut in two cf32 blocks, scaled back by the block's scale.
	s.baseband16(defaultBlockSamples+10, 0.5)
	b0, b1 := sink.next(t), sink.next(t)
	if b0.Format != driver.FormatCF32 || b0.Len() != defaultBlockSamples || b1.Len() != 10 || !b0.Retuned || b1.Retuned ||
		b0.Center != 118_000_000 || b0.Rate != 2_400_000 || b1.Seq != b0.Seq+1 {
		t.Fatalf("blocks %+v / %+v", b0, b1)
	}
	i3 := math.Float32frombits(binary.LittleEndian.Uint32(b0.Samples[8*3:]))
	q3 := math.Float32frombits(binary.LittleEndian.Uint32(b0.Samples[8*3+4:]))
	if i3 != 3*0.5/32768 || q3 != -3*0.5/32768 {
		t.Fatalf("sample 3 = %g,%g", i3, q3)
	}
	b0.Release()
	b1.Release()
	// An error answer and a compressed block nobody asked for are set aside, not fatal.
	s.send(pktError, []byte{2})
	s.send(pktBasebandCompressed, make([]byte, 16))
	// The server changes its rate: the next block is marked.
	s.rate(1_200_000)
	s.baseband16(4, 1)
	b := sink.next(t)
	if !b.Retuned || b.Rate != 1_200_000 || dev.Refused() != 2 {
		t.Fatalf("after rate change %+v refused %d", b, dev.Refused())
	}
	b.Release()
	// A retune while streaming: its ack is taken by the reader.
	wait = async(func() error { return dev.SetCenter(127_000_000) })
	s.expect(cmdSetFrequency, f64(127_000_000))
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	s.ack(cmdSetFrequency)
	s.baseband16(4, 1)
	if b = sink.next(t); !b.Retuned || b.Center != 127_000_000 {
		t.Fatalf("after retune %+v", b)
	}
	b.Release()
}

func TestSession_ReconnectReplaysTheCentre(t *testing.T) {
	d := newDialer(t)
	dev, s := openDev(t, d, Options{})
	wait := async(func() error { return dev.SetCenter(121_500_000) })
	s.expect(cmdSetFrequency, f64(121_500_000))
	s.ack(cmdSetFrequency)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	sink := chanSink{ch: make(chan *driver.Block, 16)}
	wait = async(func() error { return dev.Start(context.Background(), sink) })
	s.expect(cmdStart, nil)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	s.baseband16(4, 1)
	b0 := sink.next(t)
	seq0 := b0.Seq
	b0.Release()
	_ = s.conn.Close() // the link breaks
	s2 := d.next()
	handshake(s2, 2_400_000, pcmInt16)
	s2.expect(cmdSetFrequency, f64(121_500_000))
	s2.ack(cmdSetFrequency)
	s2.expect(cmdStart, nil)
	s2.baseband16(4, 1)
	b := sink.next(t)
	if !b.Retuned || b.Seq != seq0+2 || dev.Reconnects() != 1 {
		t.Fatalf("after reconnect %+v (first seq %d), %d reconnects", b, seq0, dev.Reconnects())
	}
	b.Release()
}

func TestSession_EndsWithoutReconnect(t *testing.T) {
	d := newDialer(t)
	dev, s := openDev(t, d, Options{NoReconnect: true})
	sink := chanSink{ch: make(chan *driver.Block, 4)}
	wait := async(func() error { return dev.Start(context.Background(), sink) })
	s.expect(cmdStart, nil)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	s.send(pktCommand, cmdBody(cmdDisconnect, nil))
	select {
	case <-dev.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end")
	}
	if !errors.Is(dev.Err(), driver.ErrLost) {
		t.Fatalf("err %v", dev.Err())
	}
}

func TestOpen_BusyMalformedAndSampleChoice(t *testing.T) {
	d := newDialer(t)
	o := Options{Addr: "h", Dial: d.Dial, clock: instant{}}
	wait := async(func() error { _, err := Open(context.Background(), o); return err })
	d.next().send(pktCommand, cmdBody(cmdDisconnect, nil))
	if err := wait(); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("second client: %v", err)
	}
	wait = async(func() error { _, err := Open(context.Background(), o); return err })
	s := d.next()
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = s.conn.Write([]byte{0, 0, 0, 0, 4, 0, 0, 0}) // a size smaller than the header
	if err := wait(); !errors.Is(err, ErrProtocol) {
		t.Fatalf("bad size: %v", err)
	}
	if _, err := Open(context.Background(), Options{Addr: "h", Samples: 9}); err == nil {
		t.Fatal("unknown sample choice accepted")
	}
	var dev *Device
	o.Samples = Samples8
	wait = async(func() (err error) { dev, err = Open(context.Background(), o); return })
	handshake(d.next(), 1_000_000, pcmInt8)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	dev.Close()
}

func TestSamples_Int8AndFloat(t *testing.T) {
	body := []byte{0, 0, byte(pcmInt8), 0, 0, 0, 0, 0, 64, 0xC0}
	binary.LittleEndian.PutUint32(body[4:8], math.Float32bits(2))
	s, err := parseSamples(body)
	if err != nil || s.n != 1 {
		t.Fatal(s, err)
	}
	out := make([]byte, 8)
	s.toCF32(out, 0, 1)
	if i, q := math.Float32frombits(binary.LittleEndian.Uint32(out)), math.Float32frombits(binary.LittleEndian.Uint32(out[4:])); i != 1 || q != -1 {
		t.Fatalf("int8 %g %g", i, q)
	}
	f := make([]byte, sampleHeader+8)
	binary.LittleEndian.PutUint16(f[2:4], uint16(pcmFloat32))
	binary.LittleEndian.PutUint32(f[8:], math.Float32bits(0.25))
	binary.LittleEndian.PutUint32(f[12:], math.Float32bits(-0.5))
	s, _ = parseSamples(f)
	s.toCF32(out, 0, 1)
	if math.Float32frombits(binary.LittleEndian.Uint32(out[4:])) != -0.5 {
		t.Fatal("float32 pass-through")
	}
	if _, err := parseSamples([]byte{0, 0, 9, 0, 0, 0, 0, 0}); !errors.Is(err, ErrProtocol) {
		t.Fatal("unknown sample type")
	}
	if _, err := parseSamples(append(make([]byte, sampleHeader), 1, 2, 3)); !errors.Is(err, ErrProtocol) {
		t.Fatal("ragged int8 data")
	}
}
