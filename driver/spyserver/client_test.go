package spyserver

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// fakeServer is one SpyServer connection over net.Pipe: it records the commands and sends what the test asks.
type fakeServer struct {
	conn net.Conn
	cmds chan [3]uint32 // command type, setting, value
}

func (s *fakeServer) message(t *testing.T, kind uint16, seq uint32, body []byte) {
	t.Helper()
	h := binary.LittleEndian.AppendUint32(nil, ProtocolVersion)
	h = binary.LittleEndian.AppendUint32(h, uint32(kind))
	h = binary.LittleEndian.AppendUint32(h, 1)
	h = binary.LittleEndian.AppendUint32(h, seq)
	h = binary.LittleEndian.AppendUint32(h, uint32(len(body)))
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := s.conn.Write(append(h, body...)); err != nil {
		t.Errorf("server write: %v", err)
	}
}

func words(v ...uint32) []byte {
	var b []byte
	for _, w := range v {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return b
}

// rtlInfo is an RTL-SDR at 2.4 MS/s with 8 decimation stages.
func rtlInfo(forced uint32) []byte {
	return words(3, 0x1234, 2_400_000, 2_400_000, 8, 1, 29, 24_000_000, 1_700_000_000, 8, 0, forced)
}

func syncBody(control bool, iqCenter uint32) []byte {
	c := uint32(0)
	if control {
		c = 1
	}
	return words(c, 5, iqCenter, iqCenter, iqCenter, 131_000_000, 132_000_000, 131_000_000, 132_000_000)
}

type fake struct {
	info, sync []byte
	servers    chan *fakeServer
}

func (f *fake) dial(context.Context, string) (net.Conn, error) {
	cli, srv := net.Pipe()
	s := &fakeServer{conn: srv, cmds: make(chan [3]uint32, 256)}
	go func() {
		greeted := false
		var h [8]byte
		for {
			if _, err := io.ReadFull(srv, h[:]); err != nil {
				return
			}
			kind := binary.LittleEndian.Uint32(h[:])
			body := make([]byte, binary.LittleEndian.Uint32(h[4:]))
			if _, err := io.ReadFull(srv, body); err != nil {
				return
			}
			c := [3]uint32{kind}
			if kind == cmdSetSetting {
				c[1], c[2] = binary.LittleEndian.Uint32(body), binary.LittleEndian.Uint32(body[4:])
			}
			if kind != cmdPing {
				s.cmds <- c
			}
			if kind == cmdHello && !greeted {
				greeted = true
				go func() {
					for _, m := range [][]byte{f.info, f.sync} {
						k := msgDeviceInfo
						if len(m) == clientSyncBytes {
							k = msgClientSync
						}
						h := words(ProtocolVersion, uint32(k), 0, 0, uint32(len(m)))
						if _, err := srv.Write(append(h, m...)); err != nil {
							return
						}
					}
					f.servers <- s
				}()
			}
		}
	}()
	return cli, nil
}

func (s *fakeServer) expect(t *testing.T, want ...[3]uint32) {
	t.Helper()
	for i, w := range want {
		select {
		case got := <-s.cmds:
			if got != w {
				t.Fatalf("command %d = %v, want %v", i, got, w)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("command %d (%v) never arrived", i, w)
		}
	}
}

type sink chan driver.Block

func (s sink) Push(b *driver.Block) {
	c := *b
	c.Samples = append([]byte(nil), b.Samples...)
	b.Release()
	s <- c
}

func next(t *testing.T, s sink) driver.Block {
	t.Helper()
	select {
	case b := <-s:
		return b
	case <-time.After(5 * time.Second):
		t.Fatal("no block")
		return driver.Block{}
	}
}

func open(t *testing.T, f *fake, o Options) (*Device, *fakeServer) {
	t.Helper()
	o.Addr, o.Dial, o.pingEvery = "radio.example", f.dial, time.Hour
	d, err := Open(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	s := <-f.servers
	s.expect(t, [3]uint32{cmdHello})
	return d, s
}

func newFake(control bool) *fake {
	return &fake{info: rtlInfo(0), sync: syncBody(control, 131_500_000), servers: make(chan *fakeServer, 4)}
}

func TestHandshakeStreamAndGaps(t *testing.T) {
	f := newFake(true)
	d, s := open(t, f, Options{Rate: 240_000})
	// 2.4 MS/s >> 3 = 300 kS/s is the lowest offered rate of at least 240 kS/s.
	s.expect(t, [3]uint32{cmdSetSetting, setStreamingMode, 1}, [3]uint32{cmdSetSetting, setIQFormat, fmtInt16},
		[3]uint32{cmdSetSetting, setIQDecimation, 3})
	if d.Rate() != 300_000 || d.ReadOnly() || d.Info().Tuner != "RTL-SDR" {
		t.Fatalf("rate %d, info %+v", d.Rate(), d.Info())
	}
	if err := d.SetCenter(131_725_000); err != nil {
		t.Fatal(err)
	}
	s.expect(t, [3]uint32{cmdSetSetting, setIQFrequency, 131_725_000})
	out := make(sink, 8)
	if err := d.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	s.expect(t, [3]uint32{cmdSetSetting, setStreamingEnabled, 1})
	if err := d.SetSampleRate(600_000); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("a new rate while streaming: %v", err)
	}
	go func() {
		s.message(t, msgIQInt16, 7, []byte{1, 0, 2, 0, 3, 0, 4, 0})
		s.message(t, msgPong, 0, nil)                     // not part of the IQ series
		s.message(t, msgClientSync, 0, syncBody(true, 1)) // neither is this
		s.message(t, msgIQInt16, 8, []byte{5, 0, 6, 0})
		s.message(t, msgIQInt16, 11, []byte{7, 0, 8, 0}) // 9 and 10 lost
	}()
	a, b, c := next(t, out), next(t, out), next(t, out)
	if a.Format != driver.FormatCS16 || a.Len() != 2 || a.Center != 131_725_000 || a.Rate != 300_000 || !a.Retuned {
		t.Fatalf("first block %+v", a)
	}
	if b.Seq != a.Seq+1 || b.Retuned {
		t.Fatalf("second block %+v", b)
	}
	if c.Seq != b.Seq+2 || d.Lost() != 2 {
		t.Fatalf("a gap must show: seq %d after %d, lost %d", c.Seq, b.Seq, d.Lost())
	}
}

func TestReadOnlyFollowsTheControllerAndTakesOver(t *testing.T) {
	f := newFake(false)
	d, s := open(t, f, Options{Rate: 240_000, CU8: true})
	s.expect(t, [3]uint32{cmdSetSetting, setStreamingMode, 1}, [3]uint32{cmdSetSetting, setIQFormat, fmtUint8},
		[3]uint32{cmdSetSetting, setIQDecimation, 3})
	if !d.ReadOnly() {
		t.Fatal("must be read-only")
	}
	if c := d.Capabilities(); c.FreqMinHz != 131_000_000 || c.FreqMaxHz != 132_000_000 {
		t.Fatalf("range of a read-only client: %d to %d", c.FreqMinHz, c.FreqMaxHz)
	}
	if err := d.SetCenter(436_000_000); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("a frequency out of reach: %v", err)
	}
	if err := d.SetCenter(131_725_000); err != nil { // inside the allowed range
		t.Fatal(err)
	}
	s.expect(t, [3]uint32{cmdSetSetting, setIQFrequency, 131_725_000})
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 99}); err != nil {
		t.Fatal(err)
	}
	out := make(sink, 8)
	if err := d.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	s.expect(t, [3]uint32{cmdSetSetting, setStreamingEnabled, 1})
	go s.message(t, msgIQUint8, 1, []byte{127, 128})
	if b := next(t, out); b.Center != 131_500_000 {
		t.Fatalf("read-only: the centre is the server's, got %d", b.Center)
	}
	go func() {
		s.message(t, msgClientSync, 0, syncBody(true, 131_500_000))
		s.message(t, msgIQUint8, 2, []byte{127, 128})
	}()
	b := next(t, out)
	s.expect(t, [3]uint32{cmdSetSetting, setIQDecimation, 3}, [3]uint32{cmdSetSetting, setIQFrequency, 131_725_000},
		[3]uint32{cmdSetSetting, setGain, 29})
	if b.Center != 131_725_000 || !b.Retuned {
		t.Fatalf("after taking over: %+v", b)
	}
}

func TestReconnectsAndResendsTheSettings(t *testing.T) {
	f := newFake(true)
	d, s := open(t, f, Options{Rate: 240_000, clock: noWait{}})
	s.expect(t, [3]uint32{cmdSetSetting, setStreamingMode, 1}, [3]uint32{cmdSetSetting, setIQFormat, fmtInt16},
		[3]uint32{cmdSetSetting, setIQDecimation, 3})
	out := make(sink, 8)
	if err := d.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	_ = s.conn.Close()
	s2 := <-f.servers
	s2.expect(t, [3]uint32{cmdHello}, [3]uint32{cmdSetSetting, setStreamingMode, 1}, [3]uint32{cmdSetSetting, setIQFormat, fmtInt16},
		[3]uint32{cmdSetSetting, setIQDecimation, 3}, [3]uint32{cmdSetSetting, setStreamingEnabled, 1})
}

type noWait struct{}

func (noWait) Now() time.Time                                   { return time.Now() }
func (noWait) Sleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

func TestRefusals(t *testing.T) {
	busy := &fake{info: words(0, 0, 1, 1, 0, 0, 0, 0, 1, 0, 0, 0), sync: syncBody(true, 0), servers: make(chan *fakeServer, 1)}
	if _, err := Open(context.Background(), Options{Addr: "x", Dial: busy.dial}); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("no receiver offered: %v", err)
	}
	int24 := &fake{info: rtlInfo(fmtInt24), sync: syncBody(true, 0), servers: make(chan *fakeServer, 1)}
	if _, err := Open(context.Background(), Options{Addr: "x", Dial: int24.dial}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("forced 24-bit: %v", err)
	}
	if _, err := parseHeader(words(0x30_00_00_00, 0, 0, 0, 4)); !errors.Is(err, ErrProtocol) {
		t.Fatal("another protocol must be refused")
	}
	if _, err := parseHeader(words(ProtocolVersion, 100, 0, 0, maxBodyBytes+1)); !errors.Is(err, ErrProtocol) {
		t.Fatal("an oversized body must be refused")
	}
	for in, want := range map[string]string{"spyserver://h:1": "h:1", "h": "h:5555", "sdr://h:5555/": "h:5555"} {
		if got, err := ParseAddr(in); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	if _, err := ParseAddr(""); err == nil {
		t.Error("empty address")
	}
}
