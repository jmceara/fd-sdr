package adsb

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"time"
)

// Adaptive says how GainAuto looks for the gain. Two controls can work
// together; with neither the gain stays at the highest allowed.
//
// The range control wants the highest gain whose noise is still RangeTarget dB
// under full scale: with less, weak messages drown in the noise of the
// converter; with more, the noise takes the room the strong ones need. It
// starts at the top, goes down as far as the noise tells, then tries one step
// up at a time until one goes too far. More noise later lowers the gain again.
//
// The burst control watches for loud pieces of signal that gave no message:
// aircraft so close that they overload the receiver. Many of them lower the
// gain by one step; long quiet lets it return.
//
// The zero value of every number is its default.
type Adaptive struct {
	Range            bool
	RangeTarget      float64       // dB, default 30
	RangePercentile  int           // of the noise measurements that counts as the noise, default 40
	RangeAlpha       float64       // weight of the newest second in the noise, 0…1, default 0.3
	RangeChangeDelay time.Duration // wait after a change of gain, default 10 s
	RangeScanDelay   time.Duration // after a decrease because of noise, until higher gains are tried again, default 5 min
	RangeRescanDelay time.Duration // between routine tries of a higher gain, default 1 h

	Burst            bool
	BurstLoudRate    float64       // loud bursts per second that are too many, default 5
	BurstLoudRun     int           // seconds in a row of them before the gain goes down, default 10
	BurstQuietRate   float64       // bursts per second that are few, default 1
	BurstQuietRun    int           // seconds in a row of them before it goes up, default 60
	BurstAlpha       float64       // weight of the newest second in the rate, default 0.3
	BurstChangeDelay time.Duration // wait after a change of gain, default 5 s

	MinDB, MaxDB float64 // limits of the gain; MaxDB 0: none
	DutyCycle    int     // percentage of the signal that is measured, default 100
}

// withDefaults fills the zero values in and checks the others.
func (a Adaptive) withDefaults() (Adaptive, error) {
	var errs []error
	number := func(v *float64, def, lo, hi float64, what string) {
		if *v == 0 {
			*v = def
		}
		if !(*v >= lo && *v <= hi) {
			errs = append(errs, fmt.Errorf("adsb: %s %g: want %g to %g", what, *v, lo, hi))
		}
	}
	whole := func(v *int, def, lo, hi int, what string) {
		f := float64(*v)
		number(&f, float64(def), float64(lo), float64(hi), what)
		*v = int(f)
	}
	wait := func(v *time.Duration, def time.Duration, what string) {
		s := v.Seconds()
		number(&s, def.Seconds(), 1, 7*86400, what+" (s)")
		*v = time.Duration(s * float64(time.Second))
	}
	number(&a.RangeTarget, 30, 5, 45, "dynamic range target")
	whole(&a.RangePercentile, 40, 1, 99, "noise percentile")
	number(&a.RangeAlpha, 0.3, 0.001, 1, "smoothing of the noise")
	wait(&a.RangeChangeDelay, 10*time.Second, "range change delay")
	wait(&a.RangeScanDelay, 5*time.Minute, "range scan delay")
	wait(&a.RangeRescanDelay, time.Hour, "range rescan delay")
	number(&a.BurstLoudRate, 5, 0.01, 10000, "loud burst rate")
	number(&a.BurstQuietRate, 1, 0.01, 10000, "quiet burst rate")
	whole(&a.BurstLoudRun, 10, 1, 86400, "loud run length")
	whole(&a.BurstQuietRun, 60, 1, 86400, "quiet run length")
	number(&a.BurstAlpha, 0.3, 0.001, 1, "smoothing of the bursts")
	wait(&a.BurstChangeDelay, 5*time.Second, "burst change delay")
	whole(&a.DutyCycle, 100, 1, 100, "duty cycle")
	if a.BurstQuietRate > a.BurstLoudRate {
		errs = append(errs, errors.New("adsb: the quiet burst rate is above the loud one"))
	}
	if a.MaxDB != 0 && a.MinDB > a.MaxDB {
		errs = append(errs, errors.New("adsb: the lowest gain is above the highest"))
	}
	return a, errors.Join(errs...)
}

// levels is what the control needs to know of one second of signal.
type levels struct {
	noiseDB float64 // dBFS
	bursts  float64 // loud ones without a message, per second
}

// steering decides the gain from one measurement per second. Not safe for
// concurrent use.
type steering struct {
	cfg    Adaptive
	table  []float64 // allowed gains, ascending
	idx    int
	ceil   int // highest index the bursts allow
	second time.Duration

	noise     float64 // smoothed, dBFS
	hasNoise  bool
	settleAt  time.Duration // the range control sleeps until then
	climbing  bool          // trying one step after another
	climbAt   time.Duration // next climb
	from      int           // the gain before a decrease that is on trial, −1 for none
	fromNoise float64       // and its noise
	holdUntil time.Duration // noise the gain does not change is accepted until then
	rate      float64
	hasRate   bool
	burstFrom time.Duration // the burst control sleeps until then
	loud      int
	quiet     int
}

// newSteering starts at the highest gain allowed; cfg has its defaults. nil
// when the limits leave nothing.
func newSteering(cfg Adaptive, gains []float64) *steering {
	t := slices.Clone(gains)
	slices.Sort(t)
	const eps = 0.05 // the tables are in tenths
	t = slices.DeleteFunc(slices.Compact(t), func(g float64) bool {
		return g < cfg.MinDB-eps || cfg.MaxDB != 0 && g > cfg.MaxDB+eps
	})
	if len(t) == 0 {
		return nil
	}
	return &steering{cfg: cfg, table: t, idx: len(t) - 1, ceil: len(t) - 1, from: -1,
		settleAt: cfg.RangeChangeDelay / 5, climbAt: cfg.RangeRescanDelay}
}

func (s *steering) gain() float64 { return s.table[s.idx] }

// startAt moves the waits of a control created at stream time t.
func (s *steering) startAt(t time.Duration) {
	s.settleAt += t
	s.climbAt += t
}

// active: there is something to decide.
func (s *steering) active() bool { return (s.cfg.Range || s.cfg.Burst) && len(s.table) > 1 }

// observe takes the measurement of the second that ended at now and reports
// whether the gain changed.
func (s *steering) observe(now time.Duration, l levels) bool {
	was := s.idx
	if s.cfg.Burst {
		s.bursts(now, l.bursts)
	}
	if s.idx == was && s.cfg.Range {
		s.dynamicRange(now, l.noiseDB)
	}
	if s.idx == was {
		return false
	}
	// What was measured belongs to the old gain.
	s.hasNoise, s.hasRate = false, false
	s.settleAt, s.burstFrom = now+s.cfg.RangeChangeDelay, now+s.cfg.BurstChangeDelay
	return true
}

func (s *steering) bursts(now time.Duration, rate float64) {
	if now < s.burstFrom {
		return
	}
	if s.hasRate {
		rate = s.rate + s.cfg.BurstAlpha*(rate-s.rate)
	}
	s.rate, s.hasRate = rate, true
	switch {
	case rate >= s.cfg.BurstLoudRate:
		s.loud, s.quiet = s.loud+1, 0
	case rate <= s.cfg.BurstQuietRate:
		s.loud, s.quiet = 0, s.quiet+1
	default:
		s.loud, s.quiet = 0, 0
	}
	if s.loud >= s.cfg.BurstLoudRun {
		s.loud = 0
		s.idx = max(s.idx-1, 0)
		s.ceil, s.climbing = s.idx, false
	}
	if s.quiet >= s.cfg.BurstQuietRun && s.ceil < len(s.table)-1 {
		s.quiet = 0
		s.ceil++
		if !s.cfg.Range {
			s.idx = s.ceil
		} else {
			s.climbing = true
		}
	}
}

// rangeSlack is how far the noise may pass its limit before a settled gain is
// given up.
const rangeSlack = 0.5

// uselessFall: noise that falls by less than this share of a decrease of the
// gain does not come through the amplifier, and less gain only loses messages.
const uselessFall = 0.25

func (s *steering) dynamicRange(now time.Duration, noiseDB float64) {
	if now < s.settleAt {
		return
	}
	if s.hasNoise {
		noiseDB = s.noise + s.cfg.RangeAlpha*(noiseDB-s.noise)
	}
	s.noise, s.hasNoise = noiseDB, true
	missing := s.cfg.RangeTarget + noiseDB // dB the noise is too high
	from := s.from
	s.from = -1
	if from > s.idx && missing > 0 && s.fromNoise-noiseDB < uselessFall*(s.table[from]-s.table[s.idx]) {
		s.idx, s.climbing = min(from, s.ceil), false
		s.holdUntil = now + s.cfg.RangeRescanDelay
		s.climbAt = s.holdUntil
		return
	}
	if now < s.holdUntil && noiseDB < s.fromNoise+3 {
		return
	}
	limit := rangeSlack
	if s.climbing {
		limit = 0
	}
	switch {
	case missing > limit && s.idx > 0:
		to := s.idx - 1
		if s.climbing {
			// The step before was the right one.
			s.climbing, s.climbAt = false, now+s.cfg.RangeRescanDelay
		} else {
			// The noise falls about as fast as the gain at most, so nothing
			// above this can be enough. Gain tables are not exact: after a
			// long way down, see whether the next one up is.
			for to > 0 && s.table[to] > s.table[s.idx]-missing {
				to--
			}
			s.climbing = to < s.idx-1
			s.climbAt = now + s.cfg.RangeScanDelay
			s.from, s.fromNoise = s.idx, noiseDB
		}
		s.idx = to
	case missing > 0:
		s.climbing = false
	case s.idx >= s.ceil:
		s.climbing = false
		if now >= s.climbAt {
			s.climbAt = now + s.cfg.RangeRescanDelay
		}
	case s.climbing || now >= s.climbAt:
		s.climbing, s.climbAt = true, now+s.cfg.RangeRescanDelay
		s.idx++
	}
}

// meter measures the levels from the sums of the runs of noiseRun samples that
// the front end has anyway.
type meter struct {
	duty       int
	percentile int
	perRun     uint64 // ticks
	runs       int    // position in the duty cycle
	hist       [32 << 4]uint32
	n          uint32

	// Loud runs whose place in the stream was not searched yet.
	pending  [128]uint64 // start ticks, ascending
	waiting  int
	lastLoud uint64 // end of the last one without a message
	bursts   int
}

// loudRun is the sum of a run with a message whose pulses reach full scale:
// they fill half of the time, and a run may hold only half of the message.
const loudRun = fullScale / 4 * noiseRun

const dutyRuns = 100 // about 11 ms

func newMeter(cfg Adaptive, perSample int) *meter {
	return &meter{duty: cfg.DutyCycle, percentile: cfg.RangePercentile, perRun: uint64(noiseRun * perSample)}
}

// observe takes the run that starts at tick.
func (m *meter) observe(sum uint32, tick uint64) {
	at := m.runs
	m.runs = (at + 1) % dutyRuns
	if at >= m.duty {
		return
	}
	// Bins of 1/16 of an octave of amplitude, 0.4 dB.
	sum = max(sum, 16)
	e := bits.Len32(sum) - 5
	m.hist[e<<4|int(sum>>e&15)]++
	m.n++
	if sum >= loudRun && m.waiting < len(m.pending) {
		m.pending[m.waiting] = tick
		m.waiting++
	}
}

// decoded removes the loud runs a message from start to end explains.
func (m *meter) decoded(start, end uint64) {
	keep := m.pending[:0]
	for _, t := range m.pending[:m.waiting] {
		if t+m.perRun <= start || t >= end {
			keep = append(keep, t)
		}
	}
	m.waiting = len(keep)
}

// searched counts what is left before tick; runs in a row are one burst.
func (m *meter) searched(tick uint64) {
	k := 0
	for k < m.waiting && m.pending[k]+m.perRun <= tick {
		if t := m.pending[k]; t > m.lastLoud || m.lastLoud == 0 {
			m.bursts++
		}
		m.lastLoud = m.pending[k] + m.perRun
		k++
	}
	m.waiting = copy(m.pending[:], m.pending[k:m.waiting])
}

// take returns the levels of the last d of stream and starts again.
func (m *meter) take(d time.Duration) (l levels, ok bool) {
	if m.n == 0 || d <= 0 {
		return levels{}, false
	}
	want := m.n * uint32(m.percentile) / 100
	bin := 0
	for seen := m.hist[0]; seen <= want && bin < len(m.hist)-1; seen += m.hist[bin] {
		bin++
	}
	// The middle of the bin; the bins below 16 are never used.
	sum := (float64(bin&15) + 16.5) * math.Exp2(float64(bin>>4))
	mean := sum / noiseRun / fullScale
	l.noiseDB = DB(mean * mean * 4 / math.Pi) // see noiseFloor.power
	l.bursts = float64(m.bursts) / d.Seconds() * 100 / float64(m.duty)
	clear(m.hist[:])
	m.n, m.bursts = 0, 0
	return l, true
}

// discard forgets the measurements, after a change of gain.
func (m *meter) discard() {
	clear(m.hist[:])
	m.n, m.bursts, m.waiting = 0, 0, 0
}
