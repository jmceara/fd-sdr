package adsb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/dsp/simd"
)

// FrequencyHz is the reply frequency of every transponder (ICAO Annex 10
// Vol. IV §3.1.2.2.1).
const FrequencyHz = 1_090_000_000

// Sample rates the demodulator accepts.
const (
	Rate24 = 2_400_000 // recommended: more signal per bit
	Rate20 = 2_000_000
)

// Config of a Demodulator.
type Config struct {
	Rate   int           // Rate24 (default) or Rate20
	Format driver.Format // default driver.FormatCU8
	// Fix is how many wrong bits per squitter the parity may correct: 0, 1 or
	// 2 (2 accepts more false messages; see checker.accept).
	Fix int
	// NoFixDF leaves the format field out of the correction.
	NoFixDF bool
	// Sensitivity scales how far above the noise a preamble must be, in dB
	// from the default: positive finds weaker messages for more CPU.
	Sensitivity float64
	// MaxTries is how many start ticks are tried per preamble (default 3).
	MaxTries int
	// ModeAC also decodes Mode A/C replies (Rate24 only).
	ModeAC bool
	// CommD accepts DF24 (extended length messages).
	CommD bool
	// NoDCRemoval keeps the DC offset of the receiver.
	NoDCRemoval bool
	// AcceptBad also delivers the messages whose parity proves nothing, as
	// received and marked Frame.Bad. Almost all of them are noise or damaged,
	// with aircraft that do not exist: for experiments only.
	AcceptBad bool
}

// Stats counts what a Demodulator saw since it started.
type Stats struct {
	Samples     uint64
	Lost        uint64 // samples missing in the stream
	Gaps        uint64 // interruptions of the stream
	Preambles   uint64 // candidates that reached the bit decisions
	BadFormat   uint64 // candidates with an unknown downlink format
	BadCRC      uint64 // candidates whose parity fails
	UnknownICAO uint64 // address in the parity never heard before
	Accepted    uint64 // messages delivered (without Mode A/C)
	Fixed1      uint64 // of them, with one corrected bit
	Fixed2      uint64 // of them, with two
	Duplicates  uint64 // second detections of a delivered message, dropped
	ModeAC      uint64
	Bad         uint64 // delivered in spite of the parity (Config.AcceptBad)
	Strong      uint64 // messages above −3 dBFS: the receiver is near overload
	ByDF        [25]uint64
	SignalSum   float64 // Σ Frame.Signal, for the mean
	SignalPeak  float64 // strongest message
	Noise       float64 // current noise power, full scale = 1
}

// strongPower: −3 dBFS mean over a message, whose pulses then reach full scale.
const strongPower = 0.5012

const (
	// block is how many samples are worked on at a time (3.4 ms at 2.4 MS/s):
	// always the same, so that the result does not depend on how the stream is
	// cut into Process calls.
	block = 32 * noiseRun
	// lookAhead samples after a start are needed to decode it at any phase.
	lookAhead = (longTicks+2*halfBit)/5 + 8
	// gateLevel: the preamble's eight samples must exceed the eight silent ones
	// by this much of the noise each. The pulses of a preamble of amplitude A
	// cover 24 of the 40 ticks of theirs, so A adds 0.6·A.
	gateLevel = 0.75

	// Limits of a candidate, all found by experiment on simulated and recorded
	// traffic: past them the messages lost are few and the time saved is a lot.
	minAmplitude = 1.4 // of the pulses over the noise mean
	maxSilence   = 0.9 // mean level of the silences over the pulses
	minPulse     = 0.4 // weakest pulse over the mean
	minShare     = 0.8 // of the best start tick, for another to be tried
	stronger     = 1.1 // amplitude over the message being received: 0.8 dB
	minClarity   = 0.5 // clarity of the first 56 bits
	maxClarity   = 2.1 // above it the preamble was not of this message
)

// Demodulator turns samples into frames. Not safe for concurrent use.
type Demodulator struct {
	cfg     Config
	emit    func(*Frame)
	front   frontEnd
	pre     preamble
	weights []bitWeights
	check   *checker
	clk     clock

	m           []uint16 // magnitudes not finished yet
	fill        int
	pos         int // first position not searched
	mask        []byte
	sensitivity float32 // factor on the thresholds
	part        []byte  // the incomplete block at the end of the last call

	cut   bool    // samples were lost before the next frame
	busy  uint64  // end tick of the last accepted message
	level float32 // its amplitude
	last  Frame
	frame Frame // the one being decoded or delivered
	bad   Frame // the best failed try of a candidate, for AcceptBad
	badAt int   // its tick counted from m[0], −1 for none
	s     slice
	score starts
	stats Stats
	ac    modeAC
}

// NewDemodulator creates a demodulator that calls emit for every frame, in
// the order of their timestamps (a Mode A/C reply may follow Mode S messages
// up to one block younger). The frame is reused: copy what you keep.
func NewDemodulator(cfg Config, emit func(*Frame)) (*Demodulator, error) {
	if cfg.Rate == 0 {
		cfg.Rate = Rate24
	}
	if cfg.Rate != Rate24 && cfg.Rate != Rate20 {
		return nil, fmt.Errorf("adsb: sample rate %d: only %d and %d are supported", cfg.Rate, Rate24, Rate20)
	}
	if cfg.Format == 0 {
		cfg.Format = driver.FormatCU8
	}
	if cfg.Format.BytesPerSample() == 0 {
		return nil, errors.New("adsb: unknown sample format")
	}
	if cfg.ModeAC && cfg.Rate != Rate24 {
		return nil, fmt.Errorf("adsb: Mode A/C needs %d samples/s", Rate24)
	}
	if cfg.Fix < 0 || cfg.Fix > 2 {
		return nil, fmt.Errorf("adsb: correction of %d bits: 0, 1 or 2", cfg.Fix)
	}
	if cfg.MaxTries <= 0 {
		cfg.MaxTries = 3
	}
	per := TicksPerSecond / cfg.Rate
	d := &Demodulator{cfg: cfg, emit: emit, pre: newPreamble(per), weights: buildWeights(per),
		check: newChecker(cfg.Fix, !cfg.NoFixDF, cfg.CommD), clk: clock{perSample: per},
		m: make([]uint16, block+2*lookAhead+64), mask: make([]byte, (block+2*lookAhead+64)/8),
		part: make([]byte, 0, block*cfg.Format.BytesPerSample())}
	d.front.init(cfg.Format, !cfg.NoDCRemoval)
	d.front.per = uint64(per)
	d.s.weights = d.weights
	for _, w := range d.weights {
		d.s.halves += w.half
	}
	d.sensitivity = float32(math.Pow(10, -cfg.Sensitivity/20))
	return d, nil
}

// takeOver goes on from another demodulator of the same stream: its clock, its
// counters, the noise it measured and the addresses it heard.
func (d *Demodulator) takeOver(old *Demodulator) {
	d.clk.tick, d.stats = old.clk.tick, old.stats
	d.front.noise = old.front.noise
	d.check.known = old.check.known
	d.cut = old.cut
}

// Stats returns the counters.
func (d *Demodulator) Stats() Stats {
	s := d.stats
	s.Noise = d.front.noise.power()
	return s
}

// Tick is the time of the next sample.
func (d *Demodulator) Tick() uint64 {
	return d.clk.tick + uint64(len(d.part)/d.cfg.Format.BytesPerSample())*uint64(d.clk.perSample)
}

// Skip tells that n samples were lost (0: an unknown number) before the next
// Process call. What was pending is decoded first; the clock moves on.
func (d *Demodulator) Skip(n int64) {
	d.Flush()
	n = max(n, 0)
	d.clk.tick += uint64(n) * uint64(d.clk.perSample)
	d.stats.Lost += uint64(n)
	d.stats.Gaps++
	d.cut = true
}

// Flush decodes what waits for more samples, as if silence followed.
func (d *Demodulator) Flush() {
	d.samples(d.part)
	d.part = d.part[:0]
	if d.fill == 0 {
		return
	}
	end := min(d.fill+lookAhead+8, len(d.m))
	clear(d.m[d.fill:end])
	real := d.fill
	d.fill = end
	d.clk.advance(end - real)
	d.search()
	d.clk.tick -= uint64(end-real) * uint64(d.clk.perSample)
	d.fill, d.pos = 0, 0
	d.ac.pos = 0
}

// Process demodulates a piece of the stream of any length. Frames come out up
// to one block (3.4 ms) later.
func (d *Demodulator) Process(iq []byte) {
	size := block * d.cfg.Format.BytesPerSample()
	if len(d.part) > 0 {
		k := min(size-len(d.part), len(iq))
		d.part = append(d.part, iq[:k]...)
		if iq = iq[k:]; len(d.part) < size {
			return
		}
		d.samples(d.part)
		d.part = d.part[:0]
	}
	for ; len(iq) >= size; iq = iq[size:] {
		d.samples(iq[:size])
	}
	d.part = append(d.part, iq...)
}

// samples works on at most one block.
func (d *Demodulator) samples(iq []byte) {
	n := len(iq) / d.cfg.Format.BytesPerSample()
	d.front.tick = d.clk.tick
	d.front.convert(d.m[d.fill:d.fill+n], iq)
	d.fill += n
	d.clk.advance(n)
	d.stats.Samples += uint64(n)
	d.search()
	// Keep what a message starting now still needs.
	keep := d.pos
	copy(d.m, d.m[keep:d.fill])
	d.fill -= keep
	d.pos = 0
	d.ac.pos = max(d.ac.pos-keep, 0)
}

// base is the tick of m[0].
func (d *Demodulator) base() uint64 {
	return d.clk.tick - uint64(d.fill)*uint64(d.clk.perSample)
}

// search looks for messages in every position with enough samples after it.
func (d *Demodulator) search() {
	from := d.pos
	count := (d.fill - lookAhead - from) &^ 7
	if count <= 0 {
		return
	}
	noise := d.front.noise.mean
	if noise == 0 {
		return // not one run of noise seen yet
	}
	mask := d.mask[:count/8]
	d.pre.gate(mask, d.m[from:d.fill], uint16(min(gateLevel*8*noise*d.sensitivity, 32767)))
	base := d.base()
	next := 0 // positions before it belong to a finished candidate
	for w := 0; w < len(mask); w += 8 {
		var word uint64
		if w+8 <= len(mask) {
			word = binary.LittleEndian.Uint64(mask[w:])
		} else {
			for i, b := range mask[w:] {
				word |= uint64(b) << (8 * i)
			}
		}
		for word != 0 {
			j := 8*w + bits.TrailingZeros64(word)
			word &= word - 1
			if j < next {
				continue
			}
			run := 1
			for run < maxRun && j+run < count && mask[(j+run)>>3]&(1<<((j+run)&7)) != 0 {
				run++
			}
			next = j + run
			d.candidate(base, from+j, run)
		}
	}
	if d.cfg.ModeAC {
		d.searchModeAC(base, from+count)
	}
	d.pos = from + count
	if d.front.meter != nil {
		d.front.meter.searched(base + uint64(d.pos*d.clk.perSample))
	}
}

// candidate decodes the preamble that starts in one of run positions from j.
func (d *Demodulator) candidate(base uint64, j, run int) {
	per := d.clk.perSample
	score := &d.score
	i, phase, top := d.pre.fit(score, d.m, j, run)
	amp := d.pre.amplitude(top, phase)
	if amp < minAmplitude*d.front.noise.mean*d.sensitivity ||
		float32(score.silence(i)) > 8*maxSilence*amp || d.pre.weakest(d.m, j+i, phase) < minPulse*amp {
		return
	}
	best := i*per + phase
	start := base + uint64(j*per)
	// Inside a message that was just accepted, only a clearly stronger one can
	// be read; its own pulses look like preambles too.
	if start+uint64(best) < d.busy && amp < d.level*stronger {
		return
	}
	d.stats.Preambles++
	d.badAt = -1
	worst := hopeless
	for try, now := 0, top; try < d.cfg.MaxTries && float32(now) > minShare*float32(top); try++ {
		f := &d.frame
		v := d.decode(f, start+uint64(best), j*per+best, d.pre.amplitude(now, phase))
		if v == accepted {
			d.deliver(f, amp)
			return
		}
		if d.cfg.AcceptBad && v > worst && v >= badParity && bitsOf(formatOf(f.Data[0])) <= d.s.n {
			d.bad, d.badAt = *f, j*per+best
			d.bad.Tick = start + uint64(best)
		}
		if worst = max(worst, v); v == hopeless {
			break // the other ticks are no better
		}
		*score.at(i, phase) = 0
		i, phase, now = score.best(run, per)
		best = i*per + phase
	}
	switch worst {
	case badParity:
		d.stats.BadCRC++
	case unknownAddress:
		d.stats.UnknownICAO++
	case badFormat:
		d.stats.BadFormat++
	}
	if d.badAt >= 0 {
		d.deliverBad()
	}
}

// deliverBad hands out what the parity refused. It proves no address and does
// not hide what overlaps it.
func (d *Demodulator) deliverBad() {
	f := &d.bad
	f.DF = formatOf(f.Data[0])
	f.Len = bitsOf(f.DF) / 8
	f.Bad, f.Fixed, f.Interrogator = true, 0, 0
	switch f.DF {
	case DFAllCall, DFSquitter, DFNonTransponder, DFMilitary:
		f.Addr = announced(f.Data[:])
	default:
		f.Addr = Remainder(f.Bytes())
	}
	f.Signal, f.Noise = d.power(d.badAt+preambleTicks, f.Len*8), d.front.noise.power()
	f.Discontinuity = d.cut
	d.cut = false
	d.stats.Bad++
	d.emit(f)
}

// decode reads the message whose preamble starts at tick at (counted from
// m[0]); now is the same instant in stream time.
func (d *Demodulator) decode(f *Frame, now uint64, at int, amp float32) verdict {
	per := d.clk.perSample
	s := &d.s
	data := at + preambleTicks
	s.setUnit(amp / float32(per))
	s.read(d.m, data, 0)
	clear := s.clarity(shortBits)
	if clear < minClarity || clear > maxClarity {
		return hopeless
	}
	if bitsOf(formatOf(s.data[0])) == longBits || d.mayBeLong(s.data[0]) {
		s.read(d.m, data, 1)
	}
	f.Data = s.data
	v := d.check.check(f, s, now)
	if v == badFormat && !nearSquitter(s.data[0]) {
		return v // no repair makes a message of it, and a second look hardly ever
	}
	if v != accepted {
		// Take the amplitude from the bits, then their mutual interference
		// out of the decisions.
		s.unit *= s.clarity(s.n)
		again := s.refine
		if per != 5 {
			again = s.sequence
		}
		if again() {
			f.Data = s.data
			v = max(v, d.check.check(f, s, now))
		}
	}
	if v == accepted {
		f.Tick = now
		f.Signal = d.power(data, f.Len*8)
		f.Noise = d.front.noise.power()
	}
	return v
}

// mayBeLong: one wrong bit in the format field can hide a squitter.
func (d *Demodulator) mayBeLong(first byte) bool {
	if d.cfg.Fix == 0 || d.cfg.NoFixDF {
		return false
	}
	df := first >> 3
	return bits.OnesCount8(df^DFSquitter) == 1 || bits.OnesCount8(df^DFNonTransponder) == 1
}

// nearSquitter reports whether the format field is that of a squitter but for at
// most one bit.
func nearSquitter(first byte) bool {
	return squitterFormats>>(first>>3)&1 != 0
}

// squitterFormats has the bits of the formats nearSquitter accepts.
var squitterFormats = func() (set uint32) {
	for _, df := range []int{DFAllCall, DFSquitter, DFNonTransponder} {
		set |= 1 << df
		for b := range 5 {
			set |= 1 << (df ^ 1<<b)
		}
	}
	return set
}()

// power is the mean power of n bits from tick data, full scale = 1.
func (d *Demodulator) power(data, n int) float64 {
	per := d.clk.perSample
	x := d.m[data/per : (data+n*bitTicks)/per]
	return float64(simd.Energy(x)) / float64(len(x)) / (fullScale * fullScale)
}

// deliver counts the frame and hands it out unless it is a second detection
// of the last one.
func (d *Demodulator) deliver(f *Frame, amp float32) {
	end := f.Tick + uint64(preambleTicks+f.Len*8*bitTicks)
	if d.last.Len == f.Len && d.last.Data == f.Data && f.Tick < d.busy {
		d.stats.Duplicates++
		return
	}
	d.busy, d.level = end, amp
	if d.front.meter != nil {
		d.front.meter.decoded(f.Tick, end)
	}
	if d.cfg.ModeAC {
		d.ac.spans = append(d.ac.spans, [2]uint64{f.Tick, end})
	}
	d.last = *f
	f.Discontinuity = d.cut
	d.cut = false
	st := &d.stats
	st.Accepted++
	switch f.Fixed {
	case 1:
		st.Fixed1++
	case 2:
		st.Fixed2++
	}
	st.ByDF[f.DF]++
	st.SignalSum += f.Signal
	st.SignalPeak = max(st.SignalPeak, f.Signal)
	if f.Signal > strongPower {
		st.Strong++
	}
	d.emit(f)
}
