package adsb_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/jmceara/fd-sdr/adsb"
	"github.com/jmceara/fd-sdr/adsb/adsbtest"
	"github.com/jmceara/fd-sdr/driver"
)

const noise = 0.03 // −30 dBFS

func demodulate(t testing.TB, cfg adsb.Config, iq []byte, cuts ...int) ([]adsb.Frame, adsb.Stats) {
	t.Helper()
	var got []adsb.Frame
	d, err := adsb.NewDemodulator(cfg, func(f *adsb.Frame) { got = append(got, *f) })
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; len(iq) > 0; i++ {
		n := len(iq)
		if len(cuts) > 0 {
			n = min(n, cuts[i%len(cuts)])
		}
		d.Process(iq[:n])
		iq = iq[n:]
	}
	d.Flush()
	return got, d.Stats()
}

// match counts the sent messages that were received at their time, and the
// received ones nobody sent.
func match(sent []adsbtest.Sent, got []adsb.Frame) (received, wrong int) {
	next := 0
	for _, f := range got {
		found := false
		for i := next; i < len(sent) && sent[i].At*adsb.TicksPerSecond < float64(f.Tick)+100; i++ {
			at := sent[i].At * adsb.TicksPerSecond
			if at < float64(f.Tick)-2000 {
				next = i
			}
			if math.Abs(at-float64(f.Tick)) < 12 && bytes.Equal(sent[i].Data, f.Bytes()) {
				found = true
				break
			}
		}
		if found {
			received++
		} else {
			wrong++
		}
	}
	return received, wrong
}

func unhex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

var (
	me  = [7]byte{0x20, 0x2C, 0xC3, 0x71, 0xC3, 0x2C, 0xE0}
	ids = unhex("8D4840D6202CC371C32CE0576098")
)

const addr = 0x4840D6

func one(rate int, snr float64, data ...[]byte) []byte {
	s := adsbtest.Signal{Rate: rate, Seconds: 0.004 + 0.001*float64(len(data)), Noise: noise, Seed: 3}
	for i, d := range data {
		s.Replies = append(s.Replies, adsbtest.Reply{At: 0.0035 + 0.001*float64(i) + 1.7e-7*float64(i),
			Data: d, Amp: adsbtest.AmpFor(noise, snr), Offset: 2e5})
	}
	return s.Render()
}

func TestDemodulator_EveryDownlinkFormat(t *testing.T) {
	mb := [7]byte{1, 2, 3, 4, 5, 6, 7}
	cases := []struct {
		name string
		data []byte
		df   int
		iid  uint8
	}{
		{"df11 squitter", adsbtest.AllCall(addr, 0), 11, 0},
		{"df11 interrogator 5", adsbtest.AllCall(addr, 5), 11, 5},
		{"df0", adsbtest.Overlay(0, addr, 0x12345, mb), 0, 0},
		{"df4", adsbtest.Overlay(4, addr, 0x12345, mb), 4, 0},
		{"df5", adsbtest.Overlay(5, addr, 0x12345, mb), 5, 0},
		{"df16", adsbtest.Overlay(16, addr, 0x12345, mb), 16, 0},
		{"df17", ids, 17, 0},
		{"df18", adsbtest.Squitter(18, 0, 0xABCDEF, me), 18, 0},
		{"df19", adsbtest.Squitter(19, 0, 0xABCDEF, me), 19, 0},
		{"df20", adsbtest.Overlay(20, addr, 0x12345, mb), 20, 0},
		{"df21", adsbtest.Overlay(21, addr, 0x12345, mb), 21, 0},
		{"df24", adsbtest.Overlay(24, addr, 0x12345, mb), 24, 0},
	}
	for _, rate := range []int{adsb.Rate24, adsb.Rate20} {
		for _, c := range cases {
			// The squitter first: it makes the address known.
			got, _ := demodulate(t, adsb.Config{Rate: rate, CommD: true}, one(rate, 25, ids, c.data))
			if len(got) != 2 {
				t.Errorf("%d %s: %d frames, want 2", rate, c.name, len(got))
				continue
			}
			f := got[1]
			if !bytes.Equal(f.Bytes(), c.data) || f.DF != c.df || f.Interrogator != c.iid || f.Fixed != 0 {
				t.Errorf("%d %s: got %x df %d iid %d fixed %d", rate, c.name, f.Bytes(), f.DF, f.Interrogator, f.Fixed)
			}
			want := uint32(addr)
			if c.df == 18 || c.df == 19 {
				want = 0xABCDEF
			}
			if f.Addr != want {
				t.Errorf("%d %s: address %06X", rate, c.name, f.Addr)
			}
		}
	}
	if got, _ := demodulate(t, adsb.Config{}, one(adsb.Rate24, 25, ids, cases[11].data)); len(got) != 1 {
		t.Errorf("DF24 accepted without CommD: %d frames", len(got))
	}
}

func TestDemodulator_AddressParityNeedsAKnownAircraft(t *testing.T) {
	iq := one(adsb.Rate24, 25, adsbtest.Overlay(4, addr, 7, me), ids, adsbtest.Overlay(4, addr, 7, me))
	got, st := demodulate(t, adsb.Config{}, iq)
	if len(got) != 2 || got[0].DF != 17 || got[1].DF != 4 || st.UnknownICAO == 0 {
		t.Fatalf("got %d frames, %d unknown addresses", len(got), st.UnknownICAO)
	}
}

func flip(d []byte, bits ...int) []byte {
	d = bytes.Clone(d)
	for _, b := range bits {
		d[b/8] ^= 0x80 >> (b % 8)
	}
	return d
}

// A transmitted error is a certain bit, so only an aircraft already heard
// justifies the correction.
func TestDemodulator_CorrectsErrors(t *testing.T) {
	short := adsbtest.AllCall(addr, 0)
	cases := []struct {
		name string
		cfg  adsb.Config
		data []byte
		want []byte // nil: rejected
	}{
		{"off", adsb.Config{}, flip(ids, 40), nil},
		{"one", adsb.Config{Fix: 1}, flip(ids, 40), ids},
		{"in the parity", adsb.Config{Fix: 1}, flip(ids, 111), ids},
		{"in the format", adsb.Config{Fix: 1}, flip(ids, 4), ids},
		{"in the format, long as short", adsb.Config{Fix: 1}, flip(ids, 0), ids},
		{"in the format, excluded", adsb.Config{Fix: 1, NoFixDF: true}, flip(ids, 0), nil},
		{"short", adsb.Config{Fix: 1}, flip(short, 20), short},
		{"two with one allowed", adsb.Config{Fix: 1}, flip(ids, 40, 70), nil},
		{"two certain bits", adsb.Config{Fix: 2}, flip(ids, 40, 70), nil},
	}
	for _, c := range cases {
		got, st := demodulate(t, c.cfg, one(adsb.Rate24, 25, ids, c.data))
		switch {
		case c.want == nil && len(got) != 1:
			t.Errorf("%s: accepted %x", c.name, got[1].Bytes())
		case c.want != nil && (len(got) != 2 || !bytes.Equal(got[1].Bytes(), c.want) || got[1].Fixed != 1 || st.Fixed1 != 1):
			t.Errorf("%s: %d frames, %d fixed", c.name, len(got), st.Fixed1)
		}
	}
	// Never heard: rejected.
	if got, _ := demodulate(t, adsb.Config{Fix: 2}, one(adsb.Rate24, 25, flip(ids, 40))); len(got) != 0 {
		t.Errorf("corrected a certain bit of an unknown aircraft: %x", got[0].Bytes())
	}
}

// Success against signal to noise ratio (peak pulse power over the noise in
// the sampled bandwidth), the table of the documentation.
func TestDemodulator_Sensitivity(t *testing.T) {
	cases := []struct {
		rate int
		fix  int
		snr  float64
		want float64
	}{
		{adsb.Rate24, 1, 10, 0.20}, {adsb.Rate24, 1, 12, 0.70}, {adsb.Rate24, 1, 15, 0.95}, {adsb.Rate24, 1, 20, 0.98},
		{adsb.Rate20, 1, 12, 0.25}, {adsb.Rate20, 1, 15, 0.65}, {adsb.Rate20, 1, 20, 0.95},
	}
	for _, c := range cases {
		sig, sent := adsbtest.Traffic{Rate: c.rate, Seconds: 2, PerSec: 150, Aircraft: 5, Noise: noise,
			SNR: [2]float64{c.snr, c.snr}, Seed: 11}.Build()
		// Only what no other message overlaps: this is about noise.
		clear := 0
		for i, s := range sent {
			if (i == 0 || s.At-sent[i-1].At > 130e-6) && (i+1 == len(sent) || sent[i+1].At-s.At > 130e-6) {
				clear++
			}
		}
		got, _ := demodulate(t, adsb.Config{Rate: c.rate, Fix: c.fix}, sig.Render())
		ok, wrong := match(sent, got)
		share := float64(ok) / float64(clear)
		t.Logf("%.1f MS/s, SNR %4.1f dB: %3d of %3d clear messages (%.1f %%), %d wrong", float64(c.rate)/1e6, c.snr, ok, clear, 100*share, wrong)
		if share < c.want {
			t.Errorf("%d SNR %.0f dB: %.2f received, want %.2f", c.rate, c.snr, share, c.want)
		}
		if wrong > len(sent)/40 {
			t.Errorf("%d SNR %.0f dB: %d wrong of %d", c.rate, c.snr, wrong, len(sent))
		}
	}
}

func TestDemodulator_NoiseAloneGivesNothing(t *testing.T) {
	for _, rate := range []int{adsb.Rate24, adsb.Rate20} {
		iq := adsbtest.Signal{Rate: rate, Seconds: 3, Noise: noise, Seed: 9}.Render()
		got, st := demodulate(t, adsb.Config{Rate: rate, Fix: 2, Sensitivity: 3}, iq)
		if len(got) > 1 {
			t.Errorf("%d: %d messages in noise, stats %+v", rate, len(got), st)
		}
		if db := adsb.DB(st.Noise); math.Abs(db-adsb.DB(noise*noise)) > 0.7 {
			t.Errorf("%d: noise %.1f dBFS, want %.1f", rate, db, adsb.DB(noise*noise))
		}
	}
}

func TestDemodulator_StrongestOfTwoOverlappingWins(t *testing.T) {
	weak, strong := adsbtest.Squitter(17, 5, 0x111111, me), ids
	for _, late := range []float64{10e-6, 47.3e-6, 90e-6} {
		s := adsbtest.Signal{Rate: adsb.Rate24, Seconds: 0.006, Noise: noise, Seed: 1, Replies: []adsbtest.Reply{
			{At: 0.0035, Data: weak, Amp: 0.1, Offset: 1e5},
			{At: 0.0035 + late, Data: strong, Amp: 0.7, Offset: -3e5}}}
		got, _ := demodulate(t, adsb.Config{}, s.Render())
		if len(got) != 1 || !bytes.Equal(got[0].Bytes(), strong) {
			t.Errorf("%.0f µs later: %d frames", late*1e6, len(got))
		}
	}
}

func TestDemodulator_ReportsAMessageOnceAndARepetitionTwice(t *testing.T) {
	got, _ := demodulate(t, adsb.Config{Fix: 1}, one(adsb.Rate24, 30, ids, ids))
	if len(got) != 2 {
		t.Fatalf("%d frames, want 2", len(got))
	}
	if d := int64(got[1].Tick-got[0].Tick) - 12002; d < -2 || d > 2 {
		t.Errorf("1 ms and 0.17 µs apart measured as %d ticks", got[1].Tick-got[0].Tick)
	}
}

func TestDemodulator_ResultDoesNotDependOnTheBlocks(t *testing.T) {
	sig, _ := adsbtest.Traffic{Rate: adsb.Rate24, Seconds: 1, PerSec: 800, Aircraft: 20, Noise: noise,
		SNR: [2]float64{10, 30}, Seed: 2}.Build()
	iq := sig.Render()
	cfg := adsb.Config{Fix: 1, ModeAC: true}
	want, _ := demodulate(t, cfg, iq)
	if len(want) < 300 {
		t.Fatalf("only %d frames", len(want))
	}
	for _, cuts := range [][]int{{1 << 18}, {16384}, {777, 1, 40001}} {
		got, _ := demodulate(t, cfg, iq, cuts...)
		if len(got) != len(want) {
			t.Errorf("cuts %v: %d frames, want %d", cuts, len(got), len(want))
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("cuts %v: frame %d differs", cuts, i)
				break
			}
		}
	}
}

func TestDemodulator_LostSamplesMoveTheClock(t *testing.T) {
	first, second := one(adsb.Rate24, 25, ids), one(adsb.Rate24, 25, adsbtest.AllCall(addr, 0))
	var got []adsb.Frame
	d, err := adsb.NewDemodulator(adsb.Config{}, func(f *adsb.Frame) { got = append(got, *f) })
	if err != nil {
		t.Fatal(err)
	}
	d.Process(first)
	const lost = 2_400_000
	d.Skip(lost)
	if want := uint64(len(first)/2+lost) * 5; d.Tick() != want {
		t.Errorf("tick %d after the gap, want %d", d.Tick(), want)
	}
	d.Process(second)
	d.Process(first)
	d.Flush()
	if len(got) != 3 {
		t.Fatalf("%d frames, want 3", len(got))
	}
	if got[0].Discontinuity || !got[1].Discontinuity || got[2].Discontinuity {
		t.Error("only the first frame after the gap is discontinuous")
	}
	if d := int64(got[1].Tick-got[0].Tick) - int64(len(first)/2+lost)*5; d < -3 || d > 3 {
		t.Errorf("clock off by %d ticks across the gap", d)
	}
	if st := d.Stats(); st.Lost != lost || st.Gaps != 1 {
		t.Errorf("stats %+v", st)
	}
}

func TestDemodulator_SignalLevel(t *testing.T) {
	for _, snr := range []float64{15, 25} {
		got, st := demodulate(t, adsb.Config{}, one(adsb.Rate24, snr, ids))
		if len(got) != 1 {
			t.Fatalf("%d frames", len(got))
		}
		// Pulses fill half of the time.
		want := adsb.DB(noise*noise) + snr - 3
		if v := got[0].SignalDBFS(); math.Abs(v-want) > 1.5 {
			t.Errorf("signal %.1f dBFS, want %.1f", v, want)
		}
		if st.SignalPeak != got[0].Signal {
			t.Error("peak differs from the only message")
		}
	}
}

func TestDemodulator_OtherSampleFormats(t *testing.T) {
	u8 := one(adsb.Rate24, 25, ids, adsbtest.AllCall(addr, 3))
	s16, f32 := make([]byte, 2*len(u8)), make([]byte, 4*len(u8))
	for i, b := range u8 {
		v := (float64(b) - 127.5) / 127.5
		binary.LittleEndian.PutUint16(s16[2*i:], uint16(int16(v*32767)))
		binary.LittleEndian.PutUint32(f32[4*i:], math.Float32bits(float32(v)))
	}
	want, _ := demodulate(t, adsb.Config{}, u8)
	for format, iq := range map[driver.Format][]byte{driver.FormatCS16: s16, driver.FormatCF32: f32} {
		got, _ := demodulate(t, adsb.Config{Format: format}, iq, 4099)
		if len(got) != 2 || len(want) != 2 || got[1].Data != want[1].Data {
			t.Errorf("format %v: %d frames, want %d", format, len(got), len(want))
		}
	}
}

func TestDemodulator_DCOffsetIsRemoved(t *testing.T) {
	count := func(cfg adsb.Config) int {
		sig, sent := adsbtest.Traffic{Rate: adsb.Rate24, Seconds: 1.5, PerSec: 200, Aircraft: 5, Noise: 0.02,
			SNR: [2]float64{13, 13}, Seed: 4}.Build()
		sig.DC = complex(0.05, -0.04)
		got, _ := demodulate(t, cfg, sig.Render())
		ok, _ := match(sent, got)
		return ok
	}
	with, without := count(adsb.Config{}), count(adsb.Config{NoDCRemoval: true})
	if with < without*5/4 {
		t.Errorf("%d messages with DC removal, %d without", with, without)
	}
}

func TestDemodulator_ModeAC(t *testing.T) {
	// 7421 with SPI, and 1200 (Annex 10 Vol. IV §3.1.1.6.6: ABCD, 4-2-1).
	codes := [][]byte{{0x74, 0xA1}, {0x12, 0x00}}
	got, st := demodulate(t, adsb.Config{ModeAC: true}, one(adsb.Rate24, 30, codes[0], ids, codes[1]))
	if st.ModeAC != 2 {
		t.Fatalf("%d replies, want 2", st.ModeAC)
	}
	var seen [][]byte
	for _, f := range got {
		if f.DF == adsb.DFModeAC {
			seen = append(seen, bytes.Clone(f.Bytes()))
		}
	}
	if !bytes.Equal(seen[0], codes[0]) || !bytes.Equal(seen[1], codes[1]) {
		t.Errorf("read %x, want %x", seen, codes)
	}
	if got, _ := demodulate(t, adsb.Config{}, one(adsb.Rate24, 30, codes[0])); len(got) != 0 {
		t.Error("Mode A/C delivered although off")
	}
}

func TestDemodulator_DoesNotAllocate(t *testing.T) {
	sig, _ := adsbtest.Traffic{Rate: adsb.Rate24, Seconds: 0.5, PerSec: 1000, Aircraft: 20, Noise: noise,
		SNR: [2]float64{10, 30}, Seed: 2}.Build()
	iq := sig.Render()
	d, err := adsb.NewDemodulator(adsb.Config{Fix: 2, ModeAC: true}, func(*adsb.Frame) {})
	if err != nil {
		t.Fatal(err)
	}
	d.Process(iq)
	if n := testing.AllocsPerRun(3, func() { d.Process(iq) }); n != 0 {
		t.Errorf("%.0f allocations per half second of signal", n)
	}
}

func TestDemodulator_AnyBytesAreSafe(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	iq := make([]byte, 1<<20)
	for i := range iq {
		iq[i] = byte(rng.Uint32())
		if rng.IntN(3) == 0 {
			iq[i] = byte(255 * rng.IntN(2))
		}
	}
	for _, format := range []driver.Format{driver.FormatCU8, driver.FormatCS16, driver.FormatCF32} {
		demodulate(t, adsb.Config{Format: format, Fix: 2, ModeAC: true, CommD: true, Sensitivity: 20}, iq, 9999)
	}
}

func TestNewDemodulator_RefusesWhatItCannotDo(t *testing.T) {
	for _, cfg := range []adsb.Config{{Rate: 2_048_000}, {Fix: 3}, {Fix: -1}, {Rate: adsb.Rate20, ModeAC: true}, {Format: 99}} {
		if _, err := adsb.NewDemodulator(cfg, func(*adsb.Frame) {}); err == nil {
			t.Errorf("%+v accepted", cfg)
		}
	}
}

func BenchmarkDemodulator(b *testing.B) {
	for _, load := range []struct {
		name   string
		perSec float64
	}{{"quiet", 50}, {"busy", 1500}} {
		sig, _ := adsbtest.Traffic{Rate: adsb.Rate24, Seconds: 1, PerSec: load.perSec, Aircraft: 60, Noise: noise,
			SNR: [2]float64{6, 35}, Seed: 5}.Build()
		iq := sig.Render()
		b.Run(load.name, func(b *testing.B) {
			d, err := adsb.NewDemodulator(adsb.Config{Fix: 1}, func(*adsb.Frame) {})
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(iq) / 2)) // MB/s = MS/s
			for b.Loop() {
				d.Process(iq)
			}
		})
	}
}

func TestDemodulator_AcceptBad(t *testing.T) {
	broken := bytes.Clone(ids)
	broken[5] ^= 0x18
	iq := one(adsb.Rate24, 30, ids, broken, adsbtest.Overlay(4, 0x111111, 0x12345, [7]byte{}))
	if got, st := demodulate(t, adsb.Config{}, iq); len(got) != 1 || st.Bad != 0 {
		t.Errorf("%d frames without AcceptBad", len(got))
	}
	got, st := demodulate(t, adsb.Config{AcceptBad: true}, iq)
	// Noise may add others.
	var bad []adsb.Frame
	for _, f := range got {
		if f.Bad && f.SignalDBFS() > -30 {
			bad = append(bad, f)
		}
	}
	if len(bad) != 2 || st.Accepted != 1 || st.Bad < 2 {
		t.Fatalf("%d bad frames, stats %+v", len(bad), st)
	}
	if !bytes.Equal(bad[0].Bytes(), broken) || bad[0].Addr != addr || bad[0].Trusted() {
		t.Errorf("%x of %06X", bad[0].Bytes(), bad[0].Addr)
	}
	if bad[1].DF != 4 || bad[1].Addr != 0x111111 {
		t.Errorf("DF%d of %06X", bad[1].DF, bad[1].Addr)
	}
}
