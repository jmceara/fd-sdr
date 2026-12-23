package adsb

import "math"

// Downlink formats (ICAO Annex 10 Vol. IV §3.1.2.3.2.1.2 and figure 3-8).
const (
	DFShortACAS       = 0  // short air-air surveillance
	DFAltitude        = 4  // surveillance, altitude reply
	DFIdentity        = 5  // surveillance, identity reply
	DFAllCall         = 11 // all-call reply and acquisition squitter
	DFLongACAS        = 16 // long air-air surveillance
	DFSquitter        = 17 // extended squitter (ADS-B)
	DFNonTransponder  = 18 // extended squitter of a non-transponder device, TIS-B, ADS-R
	DFMilitary        = 19 // military extended squitter
	DFCommBAltitude   = 20 // Comm-B, altitude reply
	DFCommBIdentity   = 21 // Comm-B, identity reply
	DFCommD           = 24 // Comm-D, extended length message (24…31: two-bit format field)
	DFModeAC          = -1 // a Mode A/C reply, not Mode S
	noFormat          = -2 // none that can be checked
	interrogatorCodes = 80 // II 0-15 and SI 1-63 as they appear in the parity (§3.1.2.5.2.1.2)
)

// Frame is one received message. It is only valid during the callback.
type Frame struct {
	// Tick is the first edge of the preamble (of F1 for Mode A/C) in 12 MHz
	// ticks since the stream started.
	Tick uint64
	Data [14]byte
	Len  int // bytes: 7 or 14 (Mode S), 2 (Mode A/C)
	DF   int
	// Addr is the 24-bit address: announced, or recovered from the parity.
	Addr uint32
	// Interrogator is the code an all-call reply answers to (0 = squitter).
	Interrogator uint8
	// Fixed is how many bits the parity corrected.
	Fixed uint8
	// Signal is the mean power over the message and Noise the noise power,
	// both relative to full scale.
	Signal, Noise float64
	// Discontinuity marks the first frame after samples were lost: the clock
	// is approximate across the gap.
	Discontinuity bool
	// Bad marks a message whose parity proves nothing (Config.AcceptBad).
	Bad bool
}

// Bytes returns the message.
func (f *Frame) Bytes() []byte { return f.Data[:f.Len] }

// SignalDBFS is the signal power in dBFS.
func (f *Frame) SignalDBFS() float64 { return DB(f.Signal) }

// Trusted reports whether the parity itself proves the message (squitters),
// rather than a match with an address heard before.
func (f *Frame) Trusted() bool {
	if f.Bad {
		return false
	}
	switch f.DF {
	case DFSquitter, DFNonTransponder, DFMilitary:
		return true
	case DFAllCall:
		return f.Interrogator == 0
	}
	return false
}

// DB converts a power ratio to dB, −100 for nothing.
func DB(p float64) float64 {
	if p <= 1e-10 {
		return -100
	}
	return 10 * math.Log10(p)
}

// formatOf is the downlink format of a message by its first byte: five bits,
// except that a message starting with 11 has only those two (§3.1.2.3.2.1.1).
func formatOf(first byte) int {
	df := int(first >> 3)
	if df >= DFCommD {
		return DFCommD
	}
	return df
}

// bitsOf is the length of a format: the first bit tells (§3.1.2.3.2.1.1).
func bitsOf(df int) int {
	if df < 16 {
		return shortBits
	}
	return longBits
}

// verdict of the parity on one candidate.
type verdict uint8

const (
	hopeless  verdict = iota // no pulse position modulation after the preamble
	badFormat                // no such downlink format
	badParity                // a squitter whose parity fails
	unknownAddress
	accepted
)

// checker applies the parity rules.
type checker struct {
	fix    int // 0, 1 or 2 errors
	fixDF  bool
	commD  bool
	known  addresses
	single *syndromes
	double *syndromes
}

func newChecker(fix int, fixDF, commD bool) *checker {
	c := &checker{fix: fix, fixDF: fixDF, commD: commD}
	if fix >= 1 {
		c.single = oneError()
	}
	if fix >= 2 {
		c.double = twoErrors()
	}
	return c
}

func announced(d []byte) uint32 { return uint32(d[1])<<16 | uint32(d[2])<<8 | uint32(d[3]) }

// check judges the message in f.Data as received; s has the certainty of its
// bits. On acceptance it fills DF, Len, Addr, Interrogator and Fixed.
func (c *checker) check(f *Frame, s *slice, now uint64) verdict {
	df := formatOf(f.Data[0])
	n := bitsOf(df)
	short, long := remainders(&f.Data, s.n)
	rem := short
	if n == longBits {
		rem = long
	}
	take := func(addr uint32, fixed uint8) verdict {
		f.DF, f.Len, f.Addr, f.Fixed, f.Interrogator = df, n/8, addr, fixed, 0
		return accepted
	}
	res := badFormat
	if n > s.n { // a second look made a long format of what was read as a short one
		df = noFormat
	}
	switch df {
	case DFAllCall:
		addr := announced(f.Data[:])
		if rem == 0 {
			c.known.add(addr, now)
			return take(addr, 0)
		}
		if rem < interrogatorCodes && c.known.known(addr, now) {
			take(addr, 0)
			f.Interrogator = uint8(rem)
			return accepted
		}
		res = badParity
	case DFSquitter, DFNonTransponder, DFMilitary:
		if rem == 0 {
			addr := announced(f.Data[:])
			// Only a transponder answers interrogations with this address; the
			// address of a DF18 may be anonymous (DO-260B §2.2.3.2.1.2).
			if df == DFSquitter {
				c.known.add(addr, now)
			}
			return take(addr, 0)
		}
		res = badParity
	case DFShortACAS, DFAltitude, DFIdentity, DFLongACAS, DFCommBAltitude, DFCommBIdentity, DFCommD:
		if df == DFCommD && !c.commD {
			break
		}
		// The parity carries the address (§3.1.2.3.3.2.1): right when it is an
		// aircraft heard lately. There is no redundancy left to correct errors.
		if c.known.known(rem, now) {
			return take(rem, 0)
		}
		res = unknownAddress
	}
	if c.fix > 0 && c.repair(f, s, now, short, long) {
		return accepted
	}
	return res
}

// repair corrects the one or two errors that make the message an intact
// squitter (DF11, DF17 or DF18); short and long are its remainders at both
// lengths. The flipped bit may be in the format field, so both lengths are
// possible.
func (c *checker) repair(f *Frame, s *slice, now uint64, short, long uint32) bool {
	for _, n := range [2]int{longBits, shortBits} {
		if s.n < n {
			continue
		}
		if bitsOf(formatOf(f.Data[0])) != n && !c.fixDF {
			continue
		}
		rem := short
		if n == longBits {
			rem = long
		}
		if a, _, ok := c.single.find(rem, n); ok {
			if c.accept(f, s, now, n, a, -1) {
				return true
			}
		} else if c.fix >= 2 {
			if a, b, ok := c.double.find(rem, n); ok && b >= 0 && c.accept(f, s, now, n, a, b) {
				return true
			}
		}
	}
	return false
}

// accept flips bits a and b (b < 0: only a) and keeps the result when it is
// plausible. A random word looks like a squitter with one error once in
// 150 000 and with two once in 2 700, so the correction needs a second proof:
// for one error, an aircraft heard lately or an uncertain bit; for two, an
// aircraft heard lately and two uncertain bits.
func (c *checker) accept(f *Frame, s *slice, now uint64, n, a, b int) bool {
	if !c.fixDF && (a < 5 || (b >= 0 && b < 5)) {
		return false
	}
	d := f.Data
	d[a/8] ^= 0x80 >> (a % 8)
	fixed := uint8(1)
	if b >= 0 {
		d[b/8] ^= 0x80 >> (b % 8)
		fixed = 2
	}
	df := formatOf(d[0])
	if bitsOf(df) != n || (df != DFSquitter && df != DFNonTransponder && df != DFAllCall) {
		return false
	}
	addr := announced(d[:])
	known := c.known.known(addr, now)
	weakA := s.weak(a, n)
	switch {
	case b >= 0:
		if !known || !weakA || !s.weak(b, n) {
			return false
		}
	case !known && (!weakA || df == DFAllCall):
		return false
	}
	f.Data = d
	f.DF, f.Len, f.Addr, f.Fixed, f.Interrogator = df, n/8, addr, fixed, 0
	return true
}
