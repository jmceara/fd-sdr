// Package wsclient is the client side of the WebSocket protocol, written from RFC 6455, over a connection the
// caller dialled. It has what a receiver's stream needs: text messages out, whole messages in, pings answered.
// No extension, subprotocol or TLS.
package wsclient

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Opcodes (RFC 6455, section 5.2).
const (
	opContinuation = 0x0
	OpText         = 0x1
	OpBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xA
)

// acceptGUID is the constant of section 1.3 that proves the server read the key.
const acceptGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const maxControl = 125 // bytes of a control frame, section 5.5

var (
	// ErrHandshake means the peer answered but did not open a WebSocket.
	ErrHandshake = errors.New("websocket: not a WebSocket server")
	// ErrProtocol means the peer broke the framing rules or sent a message over the limit.
	ErrProtocol = errors.New("websocket: protocol error")
	// ErrClosed means the server ended the connection with a close frame.
	ErrClosed = errors.New("websocket: closed by the server")
)

// Conn is an open connection. One goroutine reads; any number may write.
type Conn struct {
	nc    net.Conn
	r     *bufio.Reader
	limit int
	wait  time.Duration // for one write

	wmu sync.Mutex
	out []byte

	msg []byte // of the last Read
}

// Accept is the Sec-WebSocket-Accept value that answers key (test servers use it too).
func Accept(key string) string {
	h := sha1.Sum([]byte(key + acceptGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

// Handshake asks the server at the other end of nc for a WebSocket at path. Messages over limit bytes are
// refused later, and a write may take up to wait. On an error, or when ctx ends meanwhile, nc is closed.
func Handshake(ctx context.Context, nc net.Conn, host, path string, limit int, wait time.Duration) (*Conn, error) {
	stop := context.AfterFunc(ctx, func() { _ = nc.Close() })
	c, err := handshake(ctx, nc, host, path, limit, wait)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = nc.Close()
		return nil, err
	}
	return c, nil
}

func handshake(ctx context.Context, nc net.Conn, host, path string, limit int, wait time.Duration) (*Conn, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	req := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: path}, Host: host, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Upgrade": {"websocket"}, "Connection": {"Upgrade"},
			"Sec-Websocket-Key": {key}, "Sec-Websocket-Version": {"13"}, "User-Agent": {"fd-sdr"}}}
	if t, ok := ctx.Deadline(); ok {
		_ = nc.SetDeadline(t)
	}
	if err := req.Write(nc); err != nil {
		return nil, err
	}
	c := &Conn{nc: nc, r: bufio.NewReaderSize(nc, 16<<10), limit: limit, wait: wait}
	resp, err := http.ReadResponse(c.r, req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrHandshake, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		return nil, fmt.Errorf("%w: it answered %q", ErrHandshake, resp.Status)
	}
	if resp.Header.Get("Sec-Websocket-Accept") != Accept(key) {
		return nil, fmt.Errorf("%w: wrong key in the answer", ErrHandshake)
	}
	return c, nc.SetDeadline(time.Time{})
}

// SetReadDeadline bounds the next reads.
func (c *Conn) SetReadDeadline(t time.Time) error { return c.nc.SetReadDeadline(t) }

// Wait returns when something can be read, or with the error of the read deadline; nothing is consumed, so
// reading may go on after a timeout.
func (c *Conn) Wait() error {
	_, err := c.r.Peek(1)
	return err
}

// Close ends the connection at once; a blocked Read returns.
func (c *Conn) Close() error { return c.nc.Close() }

// WriteText sends one text message.
func (c *Conn) WriteText(s string) error { return c.write(OpText, []byte(s)) }

// write sends one masked frame (section 5.3: every frame of a client is masked).
func (c *Conn) write(op byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	b := append(c.out[:0], 0x80|op)
	switch n := len(payload); {
	case n <= 125:
		b = append(b, 0x80|byte(n))
	case n < 1<<16:
		b = binary.BigEndian.AppendUint16(append(b, 0x80|126), uint16(n))
	default:
		b = binary.BigEndian.AppendUint64(append(b, 0x80|127), uint64(n))
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	b = append(b, mask[:]...)
	for i, v := range payload {
		b = append(b, v^mask[i&3])
	}
	c.out = b
	_ = c.nc.SetWriteDeadline(time.Now().Add(c.wait))
	_, err := c.nc.Write(b)
	return err
}

// Read returns the next message and its opcode (OpText or OpBinary). The bytes are valid until the next Read.
// An error means the connection is no longer usable.
func (c *Conn) Read() (op byte, msg []byte, err error) {
	c.msg = c.msg[:0]
	for {
		fin, kind, n, err := c.head()
		if err != nil {
			return 0, nil, err
		}
		if kind >= opClose {
			if err := c.control(fin, kind, n); err != nil {
				return 0, nil, err
			}
			continue
		}
		switch {
		case kind == opContinuation && op == 0, kind != opContinuation && op != 0, kind > OpBinary:
			return 0, nil, fmt.Errorf("%w: frame of type %d out of place", ErrProtocol, kind)
		case n > uint64(c.limit-len(c.msg)):
			return 0, nil, fmt.Errorf("%w: message over %d bytes", ErrProtocol, c.limit)
		case kind != opContinuation:
			op = kind
		}
		at := len(c.msg)
		if need := at + int(n); need > cap(c.msg) {
			c.msg = append(make([]byte, 0, max(need, 2*cap(c.msg))), c.msg...)
		}
		c.msg = c.msg[:at+int(n)]
		if _, err := io.ReadFull(c.r, c.msg[at:]); err != nil {
			return 0, nil, err
		}
		if fin {
			return op, c.msg, nil
		}
	}
}

// head reads the start of a frame.
func (c *Conn) head() (fin bool, kind byte, n uint64, err error) {
	b0, err := c.r.ReadByte()
	if err != nil {
		return false, 0, 0, err
	}
	b1, err := c.r.ReadByte()
	if err != nil {
		return false, 0, 0, err
	}
	if b0&0x70 != 0 || b1&0x80 != 0 {
		return false, 0, 0, fmt.Errorf("%w: reserved bits, or a masked frame from a server", ErrProtocol)
	}
	n = uint64(b1)
	more := 0
	switch n {
	case 126:
		more = 2
	case 127:
		more = 8
	}
	for i := range more {
		b, err := c.r.ReadByte()
		if err != nil {
			return false, 0, 0, err
		}
		if i == 0 {
			n = 0
		}
		n = n<<8 | uint64(b)
	}
	return b0&0x80 != 0, b0 & 0x0F, n, nil
}

// control handles a ping, pong or close frame, which may come between the parts of a message.
func (c *Conn) control(fin bool, kind byte, n uint64) error {
	if !fin || n > maxControl || kind > opPong {
		return fmt.Errorf("%w: bad control frame", ErrProtocol)
	}
	var buf [maxControl]byte
	body := buf[:n]
	if _, err := io.ReadFull(c.r, body); err != nil {
		return err
	}
	switch kind {
	case opPing:
		return c.write(opPong, body)
	case opClose:
		_ = c.write(opClose, body) // the answer section 5.5.1 asks for; the connection ends anyway
		if n >= 2 {
			return fmt.Errorf("%w (code %d)", ErrClosed, binary.BigEndian.Uint16(body))
		}
		return ErrClosed
	}
	return nil
}
