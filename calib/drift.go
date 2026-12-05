package calib

import (
	"math"
	"time"
)

// Drift defaults.
const (
	// DefaultDriftTau is the time constant of the drift filter: a crystal warms
	// up and ages over hours, a single transmitter is off by its own tolerance,
	// so only a long average of many transmissions says where the receiver is.
	DefaultDriftTau = 2 * time.Hour
	// DefaultMaxSlewPPMPerDay bounds how fast the estimate may move.
	DefaultMaxSlewPPMPerDay = 2.0
	// DefaultDriftMinSNRDB is the weakest transmission that counts.
	DefaultDriftMinSNRDB = 15.0
	// DefaultDriftOutlierPPM: once settled, a measurement further than this
	// from the filter is somebody else's error (a transmitter off frequency,
	// an image) and is ignored.
	DefaultDriftOutlierPPM = 8.0
	// driftSettled is the weight of evidence (seconds of strong carrier) after
	// which outliers are rejected.
	driftSettled = 60.0
)

// DriftConfig tunes a Drift; zero fields take the defaults.
type DriftConfig struct {
	Tau              time.Duration
	MaxSlewPPMPerDay float64
	MinSNRDB         float64
	OutlierPPM       float64
}

// Drift follows a receiver's residual frequency error from the carriers it
// hears: every strong transmission gives one measurement (its carrier's offset
// from the channel frequency, in ppm), weighted by its length and SNR. The
// measurements go through a first-order filter whose time constant is hours
// (Tau), and the published estimate follows the filter no faster than
// MaxSlewPPMPerDay — a real crystal drifts slowly, a burst of odd transmitters
// must not move the receiver.
//
// The error is the residual one, measured with the correction in force: after
// the caller changes the correction by c ppm it calls Shift(c) and the filter
// keeps its history. Not safe for concurrent use.
type Drift struct {
	c        DriftConfig
	filt     float64 // filtered measurement, ppm
	est      float64 // slew-limited estimate, ppm
	weight   float64 // evidence so far (seconds of carrier × SNR weight)
	last     time.Time
	n        int
	rejected int
}

// NewDrift returns a tracker with no evidence (estimate 0).
func NewDrift(c DriftConfig) *Drift {
	if c.Tau <= 0 {
		c.Tau = DefaultDriftTau
	}
	if c.MaxSlewPPMPerDay <= 0 {
		c.MaxSlewPPMPerDay = DefaultMaxSlewPPMPerDay
	}
	if c.MinSNRDB <= 0 {
		c.MinSNRDB = DefaultDriftMinSNRDB
	}
	if c.OutlierPPM <= 0 {
		c.OutlierPPM = DefaultDriftOutlierPPM
	}
	return &Drift{c: c}
}

// Observe adds one measurement: errPPM measured over dur of carrier at
// snrDB, ending at t. It reports whether the measurement was used.
func (d *Drift) Observe(t time.Time, errPPM float64, dur time.Duration, snrDB float64) bool {
	if math.IsNaN(errPPM) || math.IsInf(errPPM, 0) || dur <= 0 || snrDB < d.c.MinSNRDB {
		return false
	}
	if d.weight >= driftSettled && math.Abs(errPPM-d.filt) > d.c.OutlierPPM {
		d.rejected++
		return false
	}
	d.advance(t)
	w := min((snrDB-d.c.MinSNRDB)/10+0.1, 1) * dur.Seconds()
	if d.n == 0 {
		d.filt = errPPM
	} else {
		d.filt += min(w/d.c.Tau.Seconds(), 1) * (errPPM - d.filt)
	}
	d.weight += w
	d.n++
	return true
}

// Estimate advances the slew-limited estimate to t and returns it (ppm).
func (d *Drift) Estimate(t time.Time) float64 {
	d.advance(t)
	return d.est
}

func (d *Drift) advance(t time.Time) {
	if d.last.IsZero() {
		d.last = t
		return
	}
	dt := t.Sub(d.last)
	if dt <= 0 {
		return
	}
	d.last = t
	if d.n == 0 {
		return
	}
	step := d.c.MaxSlewPPMPerDay * dt.Hours() / 24
	d.est += max(-step, min(step, d.filt-d.est))
}

// Shift tells the tracker the correction changed by c ppm: every residual
// error it measures from now on reads c ppm higher (Correction moves the
// setting by −error, so a step of c = −e leaves a residual near zero).
func (d *Drift) Shift(c float64) {
	d.filt += c
	d.est += c
}

// Filtered is the filter's value (ppm), ahead of the slew-limited estimate.
func (d *Drift) Filtered() float64 { return d.filt }

// Observations is the number of measurements used; Rejected the outliers.
func (d *Drift) Observations() (used, rejected int) { return d.n, d.rejected }

// PulsePair measures the mean frequency of a channel's baseband from its
// lag-one autocorrelation: arg Σ x[n]·conj(x[n−1]) is the mean phase step per
// sample. On an AM transmission the carrier dominates it and the two
// sidebands, being symmetric, do not bias it; white noise adds no bias either,
// only variance. One complex multiply-add per sample.
type PulsePair struct {
	acc  complex128
	prev complex64
	have bool
	n    int
}

// Add accumulates x (continuing the previous call's samples).
func (p *PulsePair) Add(x []complex64) {
	if len(x) == 0 {
		return
	}
	var re, im float64
	prev := p.prev
	start := 0
	if !p.have {
		prev, start = x[0], 1
	}
	for _, v := range x[start:] {
		// v·conj(prev)
		a, b := float64(real(v)), float64(imag(v))
		c, d := float64(real(prev)), float64(imag(prev))
		re += a*c + b*d
		im += b*c - a*d
		prev = v
	}
	p.acc += complex(re, im)
	p.prev, p.have = prev, true
	p.n += len(x) - start
}

// Samples is the number of sample pairs accumulated.
func (p *PulsePair) Samples() int { return p.n }

// OffsetHz is the mean frequency of what was accumulated, at rate samples/s.
func (p *PulsePair) OffsetHz(rate float64) float64 {
	return math.Atan2(imag(p.acc), real(p.acc)) / (2 * math.Pi) * rate
}

// Reset forgets everything (the next Add starts a new run).
func (p *PulsePair) Reset() { *p = PulsePair{} }
