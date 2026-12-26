// Interface facts of the KiwiSDR server (command words, field widths and byte order), restated from public
// descriptions and permissively licensed clients; no code of any client or of the server is copied:
//   - layout of the SND frame: README of github.com/iikolodziej/multi-coherent-kiwisdr (MIT), "KiwiSDR protocol";
//   - path, commands and refusals: github.com/strickyak/go-kiwisdr-client (MIT) and github.com/ftl/sdrainer (MIT);
//   - meaning of the "badp" codes: what the web page of the receiver itself tells its visitors;
//   - flags of the frame: the npm package @fourscore/sdr 1.1.0 (MIT);
//   - 12 and 20.25 kHz streams, 512 samples per frame: C. Mayer, hcab14.blogspot.com, 2019.

package kiwisdr

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/jmceara/fd-sdr/driver"
)

// Every message starts with a tag of three letters.
const (
	tagBytes  = 3
	tagMsg    = "MSG" // text: "name=value name=value"
	tagSound  = "SND" // samples
	sndHeader = 7     // after the tag: flags u8, sequence u32 LE, S-meter u16 BE
	gpsHeader = 10    // before the samples of a two-channel frame: GPS time of the frame
	iqBytes   = 4     // I and Q, int16 BE
)

// Flags of a SND frame.
const (
	flagStereo       = 0x08 // two channels: I and Q
	flagCompressed   = 0x10 // ADPCM, which this client asks the server not to use
	flagLittleEndian = 0x80
)

var (
	// ErrProtocol means the peer is not a KiwiSDR, or sent something malformed.
	ErrProtocol = errors.New("kiwisdr: protocol error")
	// ErrPassword means the server refused the password, or wants one.
	ErrPassword = errors.New("kiwisdr: the server refused the password")
)

// refusal is the error of a "badp" code: nil when the connection was accepted. Despite its name, the field also
// tells refusals that have nothing to do with the password and that may pass by themselves. The other codes are
// a wrong or missing password and the refusals of an administrator, which this client never is.
func refusal(code string) error {
	switch code {
	case "0":
		return nil
	case "2":
		return fmt.Errorf("%w: the server is still starting", driver.ErrBusy)
	case "5":
		return fmt.Errorf("%w: the server takes no more connections from this address", driver.ErrBusy)
	case "6":
		return fmt.Errorf("%w: the server is updating its database", driver.ErrBusy)
	}
	return fmt.Errorf("%w (code %s)", ErrPassword, code)
}

// field is one "name=value" of a MSG.
type field struct{ name, value string }

func parseMsg(body []byte) []field {
	var out []field
	for _, w := range strings.Fields(string(body)) {
		name, value, _ := strings.Cut(w, "=")
		out = append(out, field{name, value})
	}
	return out
}

// parseRate reads a sample rate. The nominal one is an integer; the measured one has decimals.
func parseRate(s string) (float64, error) {
	r, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(r) || r < 1000 || r > 1e6 {
		return 0, fmt.Errorf("%w: sample rate %q", ErrProtocol, s)
	}
	return r, nil
}

// sound is a SND frame.
type sound struct {
	flags    byte
	sequence uint32
	smeter   uint16
	iq       []byte // interleaved int16, in the byte order the flags say; empty when it is not plain I/Q
}

func parseSound(body []byte) (sound, error) {
	if len(body) < sndHeader {
		return sound{}, fmt.Errorf("%w: short SND frame (%d bytes)", ErrProtocol, len(body))
	}
	s := sound{flags: body[0], sequence: binary.LittleEndian.Uint32(body[1:]), smeter: binary.BigEndian.Uint16(body[5:])}
	if s.flags&flagStereo == 0 || s.flags&flagCompressed != 0 {
		return s, nil
	}
	body = body[sndHeader:]
	if len(body) < gpsHeader || (len(body)-gpsHeader)%iqBytes != 0 {
		return s, fmt.Errorf("%w: SND frame with %d bytes of samples", ErrProtocol, len(body))
	}
	s.iq = body[gpsHeader:]
	return s, nil
}

// toCS16 writes the samples src as little-endian int16.
func (s sound) toCS16(dst, src []byte) {
	if s.flags&flagLittleEndian != 0 {
		copy(dst, src)
		return
	}
	for i := 0; i+1 < len(src); i += 2 {
		dst[i], dst[i+1] = src[i+1], src[i]
	}
}

// escape writes a free text as one word of a command.
func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

func cmdAuth(password string) string { return "SET auth t=kiwi p=" + escape(password) }
func cmdName(name string) string     { return "SET ident_user=" + escape(name) }

// cmdTune selects I/Q with a passband as wide as the stream, centred at hz.
func cmdTune(hz int64, rate int) string {
	return fmt.Sprintf("SET mod=iq low_cut=%d high_cut=%d freq=%d.%03d", -rate/2, rate/2, hz/1000, hz%1000)
}

func cmdGain(auto bool, db int) string {
	agc := 0
	if auto {
		agc = 1
	}
	return fmt.Sprintf("SET agc=%d hang=0 thresh=-100 slope=6 decay=1000 manGain=%d", agc, db)
}

func cmdStart(rate int) string { return fmt.Sprintf("SET AR OK in=%d out=44100", rate) }

const (
	cmdPlain     = "SET compression=0"
	cmdNoSquelch = "SET squelch=0 max=0"
	cmdKeepAlive = "SET keepalive"
)
