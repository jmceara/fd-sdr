package adsb

import (
	"encoding/hex"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/jmceara/fd-sdr/dsp/simd"
)

func fromHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Published ADS-B messages with an intact parity.
func TestRemainder_KnownMessages(t *testing.T) {
	for _, s := range []string{"8D4840D6202CC371C32CE0576098", "8D40621D58C382D690C8AC2863A7",
		"8D40621D58C386435CC412692AD6", "8D485020994409940838175B284F"} {
		m := fromHex(t, s)
		if r := Remainder(m); r != 0 {
			t.Errorf("%s: remainder %06X", s, r)
		}
		if Parity(m[:11]) != uint32(m[11])<<16|uint32(m[12])<<8|uint32(m[13]) {
			t.Errorf("%s: parity differs", s)
		}
	}
}

// Long division bit by bit, straight from the generator polynomial of ICAO
// Annex 10 Vol. IV §3.1.2.3.3.1.2, against the table.
func TestParity_AgreesWithLongDivision(t *testing.T) {
	const generator = 0x1FFF409
	rng := rand.New(rand.NewPCG(1, 1))
	for range 200 {
		m := make([]byte, []int{7, 14}[rng.IntN(2)])
		for i := range m {
			m[i] = byte(rng.Uint32())
		}
		var reg uint32
		for i := range 8 * len(m) {
			bit := uint32(0)
			if i < 8*(len(m)-3) {
				bit = uint32(m[i/8]>>(7-i%8)) & 1
			}
			reg = reg<<1 | bit
			if reg&(1<<24) != 0 {
				reg ^= generator
			}
		}
		if got := Parity(m[:len(m)-3]); got != reg {
			t.Fatalf("%x: %06X, want %06X", m, got, reg)
		}
	}
}

func TestRemainders_AreThoseOfBothLengths(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for range 1000 {
		var d [longBits / 8]byte
		for i := range d {
			d[i] = byte(rng.Uint32())
		}
		if short, long := remainders(&d, longBits); short != Remainder(d[:shortBits/8]) || long != Remainder(d[:]) {
			t.Fatalf("%x: %06x and %06x, want %06x and %06x", d, short, long, Remainder(d[:shortBits/8]), Remainder(d[:]))
		}
		if short, long := remainders(&d, shortBits); short != Remainder(d[:shortBits/8]) || long != 0 {
			t.Fatalf("%x: %06x and %06x of a short message", d, short, long)
		}
	}
}

func TestSyndromes_FindEveryErrorOnce(t *testing.T) {
	m := fromHex(t, "8D4840D6202CC371C32CE0576098")
	flip := func(d []byte, i int) { d[i/8] ^= 0x80 >> (i % 8) }
	seen := map[uint32]int{}
	for i := range 112 {
		flip(m, i)
		rem := Remainder(m)
		if j, dup := seen[rem]; dup {
			t.Errorf("bits %d and %d have the same remainder", i, j)
		}
		seen[rem] = i
		if a, _, ok := oneError().find(rem, 112); !ok || a != i {
			t.Errorf("bit %d found as %d %v", i, a, ok)
		}
		for j := i + 1; j < 112; j++ {
			flip(m, j)
			a, b, ok := twoErrors().find(Remainder(m), 112)
			if !ok || min(a, b) != i || max(a, b) != j {
				t.Fatalf("bits %d %d found as %d %d %v", i, j, a, b, ok)
			}
			flip(m, j)
		}
		flip(m, i)
	}
}

func TestAddresses_ExpireAndSurviveACrowd(t *testing.T) {
	var a addresses
	const ttl = 60 * TicksPerSecond
	a.add(0x123456, 1000)
	if !a.known(0x123456, 1000+ttl/2) {
		t.Error("forgotten too early")
	}
	if a.known(0x123456, 1000+2*ttl) {
		t.Error("remembered too long")
	}
	if a.known(0x123457, 1000) {
		t.Error("knows an address nobody added")
	}
	for i := range uint32(1000) {
		a.add(0x400000+i*7, 5000)
	}
	missing := 0
	for i := range uint32(1000) {
		if !a.known(0x400000+i*7, 6000) {
			missing++
		}
	}
	if missing > 20 {
		t.Errorf("%d of 1000 aircraft forgotten", missing)
	}
}

func TestGap_MeasuresWhatIsMissing(t *testing.T) {
	const n, rate = 2400, 2_400_000 // 1 ms blocks
	var g Gap
	step := func(seq uint64, ms int64, wantMissing int64, wantCut bool) {
		t.Helper()
		if m, cut := g.Next(seq, ms*1e6, n, rate); m != wantMissing || cut != wantCut {
			t.Errorf("block %d: missing %d cut %v, want %d %v", seq, m, cut, wantMissing, wantCut)
		}
	}
	step(10, 1000, 0, false)
	step(11, 1001, 0, false)
	step(14, 1004, 2*n, true)    // two blocks dropped
	step(16, 6005, 5000*n, true) // reopened after five seconds
	step(17, 6008, 0, false)     // jitter
	step(3, 6009, 0, true)       // a new stream
}

// Samples lost below the driver leave no hole in the numbers, only a delay that
// stays; jitter and one long stall that is caught up are not losses.
func TestGap_NoticesALossWithoutAHole(t *testing.T) {
	const n, rate = 24000, 2_400_000 // 10 ms blocks
	run := func(late func(i int) int64) (missing int64, cuts int) {
		var g Gap
		for i := range 2000 { // 20 s
			at := int64(1e18) + int64(i)*10e6 + int64(i%7)*2e6 + late(i)
			if m, cut := g.Next(uint64(i), at, n, rate); cut {
				missing += m
				cuts++
			}
		}
		return missing, cuts
	}
	if m, cuts := run(func(int) int64 { return 0 }); cuts != 0 {
		t.Errorf("jitter taken for %d losses (%d samples)", cuts, m)
	}
	if m, cuts := run(func(i int) int64 { return int64(i) * 1000 }); cuts != 0 { // 100 ppm
		t.Errorf("a slow oscillator taken for %d losses (%d samples)", cuts, m)
	}
	if m, cuts := run(func(i int) int64 { return max(0, 300e6-int64(max(0, i-700))*10e6) * int64(min(1, i/700)) }); cuts != 0 {
		t.Errorf("a stall taken for %d losses (%d samples)", cuts, m)
	}
	m, cuts := run(func(i int) int64 { return int64(min(1, i/700)) * 50e6 })
	if want := int64(rate / 20); cuts != 1 || m < want-rate/200 || m > want+rate/200 {
		t.Errorf("50 ms lost: %d cuts, %d samples, want 1 and %d", cuts, m, want)
	}
}

// Every set of kernels gives the same messages.
func TestDemodulator_KernelsAgree(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 4))
	iq := make([]byte, 1<<20)
	for i := range iq {
		iq[i] = byte(max(0, min(255, 131+20*rng.NormFloat64())))
	}
	// Messages of strong and weak pulses, at every phase and over one another.
	msg := []byte{0x8D, 0x48, 0x40, 0xD6, 0x20, 0x2C, 0xC3, 0x71, 0xC3, 0x2C, 0xE0, 0x57, 0x60, 0x98}
	for k := range 300 {
		start, amp := 3000+k*1700, 30+rng.Float64()*90
		pulse := func(tick int) {
			for i := (start*5 + k%5 + tick) / 5; i <= (start*5+k%5+tick+5)/5; i++ {
				o := overlap(i*5, i*5+5, start*5+k%5+tick, start*5+k%5+tick+halfBit)
				iq[2*i] = byte(max(0, min(255, float64(iq[2*i])+amp*float64(o)/5)))
			}
		}
		for _, at := range pulseTicks {
			pulse(at)
		}
		for b := range longBits {
			pulse(preambleTicks + 12*b + 6*int(1-msg[b/8]>>(7-b%8)&1))
		}
	}
	was := simd.Impl()
	defer simd.SetImpl(was)
	var want []Frame
	for _, name := range simd.Impls() {
		simd.SetImpl(name)
		var got []Frame
		d, err := NewDemodulator(Config{Fix: 2, Sensitivity: 3}, func(f *Frame) { got = append(got, *f) })
		if err != nil {
			t.Fatal(err)
		}
		d.Process(iq)
		d.Flush()
		if len(got) < 100 {
			t.Fatalf("%s: only %d messages", name, len(got))
		}
		if want == nil {
			want = got
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %d messages differ from the %d of %s", name, len(got), len(want), simd.Impls()[0])
		}
	}
}
