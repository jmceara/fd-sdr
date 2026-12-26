package kiwisdr

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/internal/wsclient"
)

// fakeKiwi is the server end of one net.Pipe connection: it records the commands and sends what the test asks.
type fakeKiwi struct {
	t    *testing.T
	conn net.Conn
	path string
	cmds chan string
}

// send writes one binary WebSocket message.
func (s *fakeKiwi) send(b []byte) {
	h := []byte{0x82, 126, 0, 0}
	binary.BigEndian.PutUint16(h[2:], uint16(len(b)))
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := s.conn.Write(append(h, b...)); err != nil {
		s.t.Errorf("server write: %v", err)
	}
}

func (s *fakeKiwi) msg(text string) { s.send([]byte("MSG " + text)) }

// sound sends a SND frame of I/Q samples, big-endian as the server does.
func (s *fakeKiwi) sound(seq uint32, iq ...int16) { s.send(frame(flagStereo, seq, iq...)) }

func frame(flags byte, seq uint32, iq ...int16) []byte {
	b := append([]byte(tagSound), flags)
	b = binary.LittleEndian.AppendUint32(b, seq)
	b = binary.BigEndian.AppendUint16(b, 470) // -80 dBm
	if flags&flagStereo != 0 {
		b = append(b, make([]byte, gpsHeader)...)
	}
	for _, v := range iq {
		b = binary.BigEndian.AppendUint16(b, uint16(v))
	}
	return b
}

func (s *fakeKiwi) expect(want ...string) {
	s.t.Helper()
	for _, w := range want {
		select {
		case got := <-s.cmds:
			if got != w {
				s.t.Fatalf("command %q, want %q", got, w)
			}
		case <-time.After(5 * time.Second):
			s.t.Fatalf("command %q never arrived", w)
		}
	}
}

// read passes the client's commands on, without the keep-alives of the ticker.
func (s *fakeKiwi) read(r io.Reader) {
	defer close(s.cmds)
	for {
		var h [2]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return
		}
		n := int(h[1] & 0x7f)
		if n == 126 {
			var l [2]byte
			if _, err := io.ReadFull(r, l[:]); err != nil {
				return
			}
			n = int(binary.BigEndian.Uint16(l[:]))
		}
		b := make([]byte, 4+n)
		if _, err := io.ReadFull(r, b); err != nil {
			return
		}
		for i := range b[4:] {
			b[4+i] ^= b[i&3]
		}
		s.cmds <- string(b[4:])
	}
}

type dialer struct {
	t       *testing.T
	servers chan *fakeKiwi
}

func newDialer(t *testing.T) *dialer { return &dialer{t: t, servers: make(chan *fakeKiwi, 4)} }

func (d *dialer) dial(context.Context, string) (net.Conn, error) {
	cli, srv := net.Pipe()
	d.t.Cleanup(func() { _ = srv.Close() })
	go func() {
		r := bufio.NewReader(srv)
		req, err := http.ReadRequest(r)
		if err != nil {
			return
		}
		_, _ = io.WriteString(srv, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+
			wsclient.Accept(req.Header.Get("Sec-WebSocket-Key"))+"\r\n\r\n")
		s := &fakeKiwi{t: d.t, conn: srv, path: req.URL.Path, cmds: make(chan string, 64)}
		go s.read(r)
		d.servers <- s
	}()
	return cli, nil
}

func (d *dialer) next() *fakeKiwi {
	d.t.Helper()
	select {
	case s := <-d.servers:
		return s
	case <-time.After(5 * time.Second):
		d.t.Fatal("no connection")
		return nil
	}
}

type noWait struct{}

func (noWait) Now() time.Time                                   { return time.Unix(0, 0) }
func (noWait) Sleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

func options(d *dialer) Options {
	return Options{Addr: "kiwisdr://kiwi.example", Dial: d.dial, clock: noWait{}, keepAlive: time.Hour}
}

// opening runs Open while the test plays the server.
func opening(o Options) func() (*Device, error) {
	type result struct {
		d   *Device
		err error
	}
	ch := make(chan result, 1)
	go func() { d, err := Open(context.Background(), o); ch <- result{d, err} }()
	return func() (*Device, error) { r := <-ch; return r.d, r.err }
}

func greet(s *fakeKiwi) {
	s.expect("SET auth t=kiwi p=", "SET ident_user=fd-sdr")
	s.msg("audio_init=0 audio_rate=12000 sample_rate=12001.135")
	s.msg("version_maj=1 badp=0")
}

func openDev(t *testing.T, o Options, d *dialer) (*Device, *fakeKiwi) {
	t.Helper()
	wait := opening(o)
	s := d.next()
	greet(s)
	dev, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })
	return dev, s
}

func begin(freq string) []string {
	return []string{cmdPlain, cmdNoSquelch, "SET mod=iq low_cut=-6000 high_cut=6000 freq=" + freq,
		"SET agc=1 hang=0 thresh=-100 slope=6 decay=1000 manGain=50", "SET AR OK in=12000 out=44100", cmdKeepAlive}
}

type sink chan driver.Block

func (s sink) Push(b *driver.Block) {
	c := *b
	c.Samples = append([]byte(nil), b.Samples...)
	b.Release()
	s <- c
}

func (s sink) next(t *testing.T) driver.Block {
	t.Helper()
	select {
	case b := <-s:
		return b
	case <-time.After(5 * time.Second):
		t.Fatal("no block")
		return driver.Block{}
	}
}

func TestStreamTuneGainAndGaps(t *testing.T) {
	d := newDialer(t)
	dev, s := openDev(t, options(d), d)
	if !strings.HasSuffix(s.path, "/SND") || dev.Rate() != 12000 || dev.MeasuredRate() != 12001.135 || dev.Info().ID != "kiwisdr-kiwi.example:8073" {
		t.Fatalf("path %s, rate %d (%v), info %+v", s.path, dev.Rate(), dev.MeasuredRate(), dev.Info())
	}
	if c := dev.Capabilities(); len(c.SampleRates) != 1 || c.SampleRates[0] != 12000 || c.FreqMaxHz != 30_000_000 || !c.AutoGain {
		t.Fatalf("capabilities %+v", c)
	}
	if err := dev.SetCenter(14_074_500); err != nil { // waits for Start
		t.Fatal(err)
	}
	out := make(sink, 8)
	if err := dev.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	s.expect(begin("14074.500")...)
	s.send(frame(0, 6, 1, 2)) // sound of one channel, from before the mode took effect
	s.sound(7, 1, -2, 300, -400)
	b := out.next(t)
	if b.Format != driver.FormatCS16 || b.Len() != 2 || b.Center != 14_074_500 || b.Rate != 12000 || !b.Retuned {
		t.Fatalf("first block %+v", b)
	}
	if q := int16(binary.LittleEndian.Uint16(b.Samples[6:])); q != -400 {
		t.Fatalf("second Q = %d", q)
	}
	if dbm := dev.SignalDBm(); dbm != -80 {
		t.Fatalf("signal %v dBm", dbm)
	}
	s.sound(10, 5, 6) // 8 and 9 lost
	if c := out.next(t); c.Seq != b.Seq+2 || c.Retuned || dev.Lost() != 2 {
		t.Fatalf("a gap must show: %+v, lost %d", c, dev.Lost())
	}
	if err := dev.SetCenter(7_074_000); err != nil {
		t.Fatal(err)
	}
	if err := dev.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 61.6}); err != nil {
		t.Fatal(err)
	}
	s.expect("SET mod=iq low_cut=-6000 high_cut=6000 freq=7074.000", "SET agc=0 hang=0 thresh=-100 slope=6 decay=1000 manGain=62")
	s.sound(11, make([]int16, 4096)...) // twice a block
	if e, f := out.next(t), out.next(t); !e.Retuned || e.Center != 7_074_000 || f.Retuned || e.Len()+f.Len() != 2048 || f.Seq != e.Seq+1 {
		t.Fatalf("after the retune %d+%d samples, %+v", e.Len(), f.Len(), e.Center)
	}
	for _, hz := range []int64{0, 30_000_001} {
		if dev.SetCenter(hz) == nil {
			t.Errorf("tuned to %d Hz", hz)
		}
	}
	if dev.SetSampleRate(20250) == nil || dev.SetSampleRate(12000) != nil || !errors.Is(dev.SetPPM(1), driver.ErrUnavailable) ||
		!errors.Is(dev.SetBiasTee(true), driver.ErrUnavailable) || !errors.Is(dev.Start(context.Background(), out), driver.ErrBusy) {
		t.Error("accepted what the receiver does not have")
	}
}

func TestReconnectsAndResendsTheSettings(t *testing.T) {
	d := newDialer(t)
	dev, s := openDev(t, options(d), d)
	if err := dev.SetCenter(10_136_000); err != nil {
		t.Fatal(err)
	}
	out := make(sink, 8)
	if err := dev.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	s.expect(begin("10136.000")...)
	s.sound(1, 1, 1)
	first := out.next(t)
	_ = s.conn.Close()
	refused := d.next() // first attempt: every channel is taken meanwhile
	refused.msg("too_busy=4")
	other := d.next() // second: another rate than the stream was built for
	other.msg("audio_rate=20250 badp=0")
	s = d.next()
	greet(s)
	s.expect(begin("10136.000")...)
	s.sound(1, 2, 2)
	if b := out.next(t); !b.Retuned || b.Seq != first.Seq+2 || dev.Reconnects() != 1 {
		t.Fatalf("after reconnecting %+v, first %d, %d reconnects", b, first.Seq, dev.Reconnects())
	}
}

// A server that dropped the connection between Open and Start is only a loss like any other.
func TestStartAfterTheServerDropped(t *testing.T) {
	d := newDialer(t)
	dev, s := openDev(t, options(d), d)
	_ = s.conn.Close()
	out := make(sink, 1)
	if err := dev.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	s = d.next()
	greet(s)
	s.expect(begin("15000.000")...)
	s.sound(1, 1, 1)
	out.next(t)
}

func TestEndsWithoutReconnect(t *testing.T) {
	d := newDialer(t)
	o := options(d)
	o.NoReconnect = true
	dev, s := openDev(t, o, d)
	if err := dev.Start(context.Background(), make(sink, 1)); err != nil {
		t.Fatal(err)
	}
	s.expect(begin("15000.000")...)
	s.msg("down=1")
	select {
	case <-dev.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end")
	}
	if err := dev.Err(); !errors.Is(err, driver.ErrLost) || !strings.Contains(err.Error(), "switched off") {
		t.Fatalf("err %v", err)
	}
}

func TestContextEndsTheStream(t *testing.T) {
	d := newDialer(t)
	dev, s := openDev(t, options(d), d)
	ctx, cancel := context.WithCancel(context.Background())
	if err := dev.Start(ctx, make(sink, 1)); err != nil {
		t.Fatal(err)
	}
	s.expect(begin("15000.000")...)
	cancel()
	select {
	case <-dev.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("still streaming")
	}
	if dev.Err() != nil {
		t.Fatalf("err %v", dev.Err())
	}
}

func TestKeepAlive(t *testing.T) {
	d := newDialer(t)
	o := options(d)
	o.keepAlive = time.Millisecond
	dev, s := openDev(t, o, d)
	if err := dev.Start(context.Background(), make(sink, 1)); err != nil {
		t.Fatal(err)
	}
	var seen int
	for c := range s.cmds {
		if c == cmdKeepAlive {
			if seen++; seen == 3 { // one of Start, two of the ticker
				return
			}
		}
	}
	t.Fatal("no keep-alive")
}

func TestOpenRefusals(t *testing.T) {
	for text, want := range map[string]error{"too_busy=8": driver.ErrBusy, "down=1": driver.ErrBusy, "audio_rate=12000 badp=1": ErrPassword,
		"badp=5": driver.ErrBusy, "audio_rate=12000 badp=5": driver.ErrBusy, "badp=2": driver.ErrBusy, "badp=6": driver.ErrBusy, "badp=3": ErrPassword,
		"audio_rate=fast": ErrProtocol} {
		d := newDialer(t)
		wait := opening(options(d))
		d.next().msg(text)
		if _, err := wait(); !errors.Is(err, want) {
			t.Errorf("%s: %v", text, err)
		}
	}
	gone := options(newDialer(t))
	gone.Dial = func(context.Context, string) (net.Conn, error) { return nil, errors.New("refused") }
	if _, err := Open(context.Background(), gone); !errors.Is(err, driver.ErrNotFound) {
		t.Errorf("unreachable: %v", err)
	}
}

// Some server that never judges an empty password is still usable, and secrets travel escaped.
func TestNoAnswerToThePassword(t *testing.T) {
	d := newDialer(t)
	o := options(d)
	o.grace, o.Password, o.ClientName = time.Millisecond, "a b&=1", "Test Name"
	wait := opening(o)
	s := d.next()
	s.expect("SET auth t=kiwi p=a%20b%26%3D1", "SET ident_user=Test%20Name")
	s.msg("audio_rate=12000")
	dev, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	_ = dev.Close()
}

func TestParse(t *testing.T) {
	for in, want := range map[string]string{"kiwisdr://h": "h:8073", "h:80": "h:80", "[::1]": "[::1]:8073"} {
		if got, err := ParseAddr(in); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	if _, err := ParseAddr(" "); err == nil {
		t.Error("empty address accepted")
	}
	for _, b := range [][]byte{{8, 0, 0}, frame(flagStereo, 1)[tagBytes : tagBytes+sndHeader+4], frame(flagStereo, 1, 5)[tagBytes:]} {
		if _, err := parseSound(b); !errors.Is(err, ErrProtocol) {
			t.Errorf("% x: %v", b, err)
		}
	}
	s, err := parseSound(append(frame(flagStereo|flagLittleEndian, 1)[tagBytes:], 1, 0, 2, 0))
	out := make([]byte, 4)
	s.toCS16(out, s.iq)
	if err != nil || out[0] != 1 || out[2] != 2 {
		t.Errorf("little-endian frame: % x, %v", out, err)
	}
	if s, err := parseSound(append(frame(flagStereo|flagCompressed, 1)[tagBytes:], 1, 2, 3)); err != nil || len(s.iq) != 0 {
		t.Errorf("compressed frame: %+v, %v", s, err)
	}
}

func FuzzParseSound(f *testing.F) {
	f.Add(frame(flagStereo, 1, 1, 2)[tagBytes:])
	f.Fuzz(func(t *testing.T, b []byte) {
		if s, err := parseSound(b); err == nil && len(s.iq)%iqBytes != 0 {
			t.Fatal(fmt.Sprint(len(s.iq)))
		}
	})
}
