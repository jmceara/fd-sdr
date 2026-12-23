package adsb

import "sync"

// Parity of Mode S (ICAO Annex 10 Vol. IV §3.1.2.3.3): 24 bits from the
// generator
//
//	G(x) = x²⁴+x²³+x²²+…+x¹²+x¹⁰+x³+1
//
// over the message without its last three bytes.

// generator is G(x) without its x²⁴ term.
const generator = 0xFFF409

// parityTable[b] is the remainder of b·x²⁴ divided by G(x).
var parityTable = func() (t [256]uint32) {
	for b := range t {
		r := uint32(b) << 16
		for range 8 {
			r <<= 1
			if r&(1<<24) != 0 {
				r ^= 1<<24 | generator
			}
		}
		t[b] = r
	}
	return t
}()

// Parity returns the 24-bit parity of the bytes of data.
func Parity(data []byte) uint32 { return parityFrom(0, data) }

// parityFrom continues the parity r of the bytes before data.
func parityFrom(r uint32, data []byte) uint32 {
	for _, b := range data {
		r = r<<8&0xFFFFFF ^ parityTable[byte(r>>16)^b]
	}
	return r
}

// Remainder divides a whole message (7 or 14 bytes) by the generator: the
// parity of its data xor its last 24 bits. It is 0 for an intact squitter,
// the interrogator code for an all-call reply (§3.1.2.3.3.2) and the address
// of the aircraft for the formats that overlay it on the parity.
func Remainder(msg []byte) uint32 {
	n := len(msg) - 3
	return Parity(msg[:n]) ^ last3(msg)
}

func last3(msg []byte) uint32 {
	x := msg[len(msg)-3:]
	return uint32(x[0])<<16 | uint32(x[1])<<8 | uint32(x[2])
}

// remainders is Remainder of d as a short and, when n bits of it were read, as
// a long message (0 otherwise), in one pass.
func remainders(d *[longBits / 8]byte, n int) (short, long uint32) {
	r := Parity(d[:4])
	if n >= longBits {
		long = parityFrom(r, d[4:11]) ^ last3(d[:])
	}
	return r ^ last3(d[:7]), long
}

// SetParity writes the last three bytes of msg so that its Remainder is
// overlay (0, an interrogator code or an address).
func SetParity(msg []byte, overlay uint32) {
	n := len(msg) - 3
	p := Parity(msg[:n]) ^ overlay
	msg[n], msg[n+1], msg[n+2] = byte(p>>16), byte(p>>8), byte(p)
}

// syndromes locates errors. The remainder of a message with a flipped bit
// differs from the intact one by a value that depends only on how far the bit
// is from the end, so one table of 112 positions serves both lengths; two
// flipped bits differ by the xor of their values. No two of these values are
// equal within 112 bits (checked by a test).
type syndromes struct {
	bit [longBits]uint32 // by distance from the end
	// open-addressing table: key 0 = empty
	keys []uint32
	vals []uint16 // a | b<<8, distances from the end; b = noBit for one error
}

const noBit = 0xFF

func newSyndromes(two bool) *syndromes {
	s := &syndromes{}
	size := 1 << 9
	if two {
		size = 1 << 14
	}
	s.keys, s.vals = make([]uint32, size), make([]uint16, size)
	r := uint32(1)
	for i := range s.bit {
		s.bit[i] = r
		r <<= 1
		if r&(1<<24) != 0 {
			r ^= 1<<24 | generator
		}
	}
	for a, sa := range s.bit {
		s.put(sa, uint16(a)|noBit<<8)
		if two {
			for b := a + 1; b < len(s.bit); b++ {
				s.put(sa^s.bit[b], uint16(a)|uint16(b)<<8)
			}
		}
	}
	return s
}

func (s *syndromes) slot(key uint32) int {
	i := int(key*0x9E3779B1>>8) & (len(s.keys) - 1)
	for s.keys[i] != 0 && s.keys[i] != key {
		i = (i + 1) & (len(s.keys) - 1)
	}
	return i
}

func (s *syndromes) put(key uint32, v uint16) {
	i := s.slot(key)
	s.keys[i], s.vals[i] = key, v
}

// find returns the flipped bits (from the first bit of a message of n bits)
// that explain a remainder; b < 0 for a single error.
func (s *syndromes) find(rem uint32, n int) (a, b int, ok bool) {
	i := s.slot(rem)
	if rem == 0 || s.keys[i] != rem {
		return 0, 0, false
	}
	da, db := int(s.vals[i]&0xFF), int(s.vals[i]>>8)
	if da >= n || (db != noBit && db >= n) {
		return 0, 0, false
	}
	if db == noBit {
		return n - 1 - da, -1, true
	}
	return n - 1 - da, n - 1 - db, true
}

var (
	oneError  = sync.OnceValue(func() *syndromes { return newSyndromes(false) })
	twoErrors = sync.OnceValue(func() *syndromes { return newSyndromes(true) })
)
