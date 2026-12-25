package wsclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// server accepts one WebSocket on a pipe and hands its end over; accept replaces the key's answer when set.
func server(t *testing.T, accept string) (client net.Conn, end chan net.Conn) {
	t.Helper()
	cli, srv := net.Pipe()
	t.Cleanup(func() { _ = cli.Close(); _ = srv.Close() })
	end = make(chan net.Conn, 1)
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(srv))
		if err != nil {
			return
		}
		if accept == "" {
			accept = Accept(req.Header.Get("Sec-WebSocket-Key"))
		}
		_, _ = io.WriteString(srv, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: WebSocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
		end <- srv
	}()
	return cli, end
}

func dial(t *testing.T, limit int) (*Conn, net.Conn) {
	t.Helper()
	cli, end := server(t, "")
	c, err := Handshake(context.Background(), cli, "h:1", "/x", limit, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c, <-end
}

// frame builds an unmasked frame.
func frame(first byte, body []byte) []byte {
	b := []byte{first}
	switch n := len(body); {
	case n < 126:
		b = append(b, byte(n))
	case n < 1<<16:
		b = binary.BigEndian.AppendUint16(append(b, 126), uint16(n))
	default:
		b = binary.BigEndian.AppendUint64(append(b, 127), uint64(n))
	}
	return append(b, body...)
}

// fromClient reads one masked frame.
func fromClient(t *testing.T, r io.Reader) (first byte, body []byte) {
	t.Helper()
	var h [6]byte
	if _, err := io.ReadFull(r, h[:2]); err != nil {
		t.Fatal(err)
	}
	if h[1]&0x80 == 0 || h[1]&0x7f > 125 {
		t.Fatalf("head % x", h[:2])
	}
	if _, err := io.ReadFull(r, h[2:]); err != nil {
		t.Fatal(err)
	}
	body = make([]byte, h[1]&0x7f)
	if _, err := io.ReadFull(r, body); err != nil {
		t.Fatal(err)
	}
	for i := range body {
		body[i] ^= h[2+i&3]
	}
	return h[0], body
}

// The example of section 1.3.
func TestAccept(t *testing.T) {
	if got := Accept("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatal(got)
	}
}

func TestMessagesOfEverySizeInPartsWithAPingBetween(t *testing.T) {
	c, srv := dial(t, 1<<20)
	big := bytes.Repeat([]byte{7}, 70_000)
	pong := make(chan []byte, 1)
	go func() {
		_, _ = srv.Write(frame(0x81, []byte("hi")))
		_, _ = srv.Write(frame(0x02, big[:300])) // first part
		_, _ = srv.Write(frame(0x89, []byte("p")))
		_, body := fromClient(t, srv)
		pong <- body
		_, _ = srv.Write(frame(0x00, big[300:400]))
		_, _ = srv.Write(frame(0x80, big[400:]))
		_, _ = srv.Write(frame(0x88, []byte{0x03, 0xE8}))
		_, _ = io.Copy(io.Discard, srv)
	}()
	op, msg, err := c.Read()
	if err != nil || op != OpText || string(msg) != "hi" {
		t.Fatalf("%d %q %v", op, msg, err)
	}
	if op, msg, err = c.Read(); err != nil || op != OpBinary || !bytes.Equal(msg, big) {
		t.Fatalf("%d, %d bytes, %v", op, len(msg), err)
	}
	if p := <-pong; string(p) != "p" {
		t.Fatalf("pong %q", p)
	}
	if _, _, err = c.Read(); !errors.Is(err, ErrClosed) {
		t.Fatalf("close: %v", err)
	}
}

func TestWriteTextIsMasked(t *testing.T) {
	c, srv := dial(t, 100)
	go func() { _ = c.WriteText("SET keepalive") }()
	if first, body := fromClient(t, srv); first != 0x81 || string(body) != "SET keepalive" {
		t.Fatalf("%x %q", first, body)
	}
}

func TestWaitKeepsTheConnectionUsable(t *testing.T) {
	c, srv := dial(t, 100)
	_ = c.SetReadDeadline(time.Unix(1, 0))
	var timeout net.Error
	if err := c.Wait(); !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("got %v", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	go func() { _, _ = srv.Write(frame(0x81, []byte("late"))) }()
	if _, msg, err := c.Read(); err != nil || string(msg) != "late" {
		t.Fatalf("%q %v", msg, err)
	}
}

func TestRefusesBrokenFraming(t *testing.T) {
	for name, b := range map[string][]byte{
		"too long":        frame(0x82, make([]byte, 101)),
		"continuation":    frame(0x80, []byte("x")),
		"unknown type":    frame(0x83, nil),
		"reserved bits":   frame(0xC2, nil),
		"masked":          {0x82, 0x80, 0, 0, 0, 0},
		"huge":            {0x82, 127, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"split ping":      frame(0x09, nil),
		"unknown control": frame(0x8B, nil),
	} {
		t.Run(name, func(t *testing.T) {
			c, srv := dial(t, 100)
			go func() { _, _ = srv.Write(b) }()
			if _, _, err := c.Read(); !errors.Is(err, ErrProtocol) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestHandshakeRefusals(t *testing.T) {
	cli, _ := server(t, "bm90IHRoZSBrZXk=")
	if _, err := Handshake(context.Background(), cli, "h", "/", 100, time.Second); !errors.Is(err, ErrHandshake) {
		t.Fatalf("wrong key: %v", err)
	}
	cli, srv := net.Pipe()
	defer srv.Close()
	go func() {
		_, _ = http.ReadRequest(bufio.NewReader(srv))
		_, _ = io.WriteString(srv, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	}()
	if _, err := Handshake(context.Background(), cli, "h", "/", 100, time.Second); !errors.Is(err, ErrHandshake) {
		t.Fatalf("web page: %v", err)
	}
	// A server that never answers does not hold a caller that gave up.
	cli, srv2 := net.Pipe()
	defer srv2.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, _ = http.ReadRequest(bufio.NewReader(srv2))
		cancel()
	}()
	if _, err := Handshake(ctx, cli, "h", "/", 100, time.Second); err == nil {
		t.Fatal("cancelled handshake succeeded")
	}
}

func FuzzRead(f *testing.F) {
	f.Add(frame(0x82, []byte("SND")))
	f.Add(append(frame(0x01, []byte("a")), frame(0x80, []byte("b"))...))
	f.Fuzz(func(t *testing.T, b []byte) {
		c := &Conn{nc: deaf{}, r: bufio.NewReader(bytes.NewReader(b)), limit: 1000, wait: time.Second}
		for {
			_, msg, err := c.Read()
			if err != nil {
				return
			}
			if len(msg) > 1000 {
				t.Fatalf("%d bytes", len(msg))
			}
		}
	})
}

// deaf takes every write.
type deaf struct{ net.Conn }

func (deaf) Write(b []byte) (int, error)      { return len(b), nil }
func (deaf) SetWriteDeadline(time.Time) error { return nil }
