package adsbtest

import (
	"math"
	"math/rand/v2"

	"github.com/jmceara/fd-sdr/adsb"
)

// AllCall is a DF11 reply of addr to interrogator code (0 = squitter).
func AllCall(addr uint32, code uint8) []byte {
	m := []byte{adsb.DFAllCall<<3 | 5, byte(addr >> 16), byte(addr >> 8), byte(addr), 0, 0, 0}
	adsb.SetParity(m, uint32(code))
	return m
}

// Squitter is an extended squitter (DF17, DF18 or DF19) with the 56-bit
// message me; low is the 3-bit CA, CF or AF field.
func Squitter(df int, low uint8, addr uint32, me [7]byte) []byte {
	m := append([]byte{byte(df<<3) | low&7, byte(addr >> 16), byte(addr >> 8), byte(addr)}, me[:]...)
	m = append(m, 0, 0, 0)
	adsb.SetParity(m, 0)
	return m
}

// Overlay is a format whose parity carries the address (DF0, 4, 5, 16, 20, 21,
// 24). body is the message after the format, right-aligned in 27 bits for the
// short ones; mb the long part.
func Overlay(df int, addr, body uint32, mb [7]byte) []byte {
	w := uint32(df)<<27 | body&(1<<27-1)
	m := []byte{byte(w >> 24), byte(w >> 16), byte(w >> 8), byte(w)}
	if df >= 16 {
		m = append(m, mb[:]...)
	}
	m = append(m, 0, 0, 0)
	adsb.SetParity(m, addr)
	return m
}

// Traffic is a random but repeatable mix of replies.
type Traffic struct {
	Rate     int
	Seconds  float64
	PerSec   float64 // messages per second (Poisson)
	Aircraft int
	Noise    float64    // RMS, full scale = 1
	SNR      [2]float64 // dB, uniform per aircraft
	Seed     uint64
}

// Sent is one transmitted message and its strength.
type Sent struct {
	Reply
	SNR float64
}

// Build draws the traffic. Half of the messages are extended squitters, the
// rest all-call and surveillance replies of the same aircraft.
func (t Traffic) Build() (Signal, []Sent) {
	rng := rand.New(rand.NewPCG(t.Seed, 7))
	type plane struct {
		addr   uint32
		snr    float64
		offset float64
	}
	planes := make([]plane, t.Aircraft)
	for i := range planes {
		planes[i] = plane{addr: rng.Uint32()&0xFFFFFF | 0x100000,
			snr: t.SNR[0] + rng.Float64()*(t.SNR[1]-t.SNR[0]), offset: (rng.Float64() - 0.5) * 1e6}
	}
	sig := Signal{Rate: t.Rate, Seconds: t.Seconds, Noise: t.Noise, Seed: t.Seed}
	var sent []Sent
	for at := 0.002; ; {
		at += rng.ExpFloat64() / t.PerSec
		if at > t.Seconds-0.001 {
			break
		}
		p := planes[rng.IntN(len(planes))]
		var me [7]byte
		for i := range me {
			me[i] = byte(rng.Uint32())
		}
		var data []byte
		switch k := rng.IntN(20); {
		case k < 10:
			data = Squitter(adsb.DFSquitter, 5, p.addr, me)
		case k < 13:
			data = AllCall(p.addr, 0)
		case k < 14:
			data = Overlay(adsb.DFShortACAS, p.addr, rng.Uint32(), me)
		case k < 16:
			data = Overlay(adsb.DFAltitude, p.addr, rng.Uint32(), me)
		case k < 17:
			data = Overlay(adsb.DFIdentity, p.addr, rng.Uint32(), me)
		case k < 18:
			data = Overlay(adsb.DFLongACAS, p.addr, rng.Uint32(), me)
		case k < 19:
			data = Overlay(adsb.DFCommBAltitude, p.addr, rng.Uint32(), me)
		default:
			data = Overlay(adsb.DFCommBIdentity, p.addr, rng.Uint32(), me)
		}
		r := Reply{At: at, Data: data, Amp: AmpFor(t.Noise, p.snr), Offset: p.offset, Phase: rng.Float64() * 2 * math.Pi}
		sig.Replies = append(sig.Replies, r)
		sent = append(sent, Sent{Reply: r, SNR: p.snr})
	}
	return sig, sent
}
