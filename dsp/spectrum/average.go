// Ported from SatWebReceiver crates/swr-dsp/src/spectrum/average.rs (relicensed under Apache-2.0 by its author).

package spectrum

import (
	"errors"
	"math"
)

// AverageMode selects how consecutive spectra are averaged. Averaging is
// always done on linear power, never on dB (the mean of dB values is biased
// low for noise); the result is converted to dBFS once.
type AverageMode uint8

const (
	// AverageOff publishes every spectrum as computed.
	AverageOff AverageMode = iota
	// AverageBlock publishes the mean of Count consecutive spectra once per Count.
	AverageBlock
	// AverageExponential publishes avg += a·(p − avg), a = 1 − e^(−dt/τ), for every spectrum.
	AverageExponential
)

// Bounds of AverageConfig.
const (
	MinBlock = 2
	MaxBlock = 256
	MinTauMs = 10
	MaxTauMs = 60000
)

// ErrAverageConfig is returned for a Count or TauMs outside its range.
var ErrAverageConfig = errors.New("spectrum: average config out of range")

// AverageConfig is the averaging mode and the parameter of each mode.
type AverageConfig struct {
	Mode  AverageMode
	Count int // block size, MinBlock..MaxBlock
	TauMs int // exponential time constant, MinTauMs..MaxTauMs
}

// DefaultAverageConfig is off, with 8 spectra per block and τ = 1 s ready.
var DefaultAverageConfig = AverageConfig{Mode: AverageOff, Count: 8, TauMs: 1000}

// Validate checks both parameters.
func (c AverageConfig) Validate() error {
	if c.Count < MinBlock || c.Count > MaxBlock || c.TauMs < MinTauMs || c.TauMs > MaxTauMs ||
		c.Mode > AverageExponential {
		return ErrAverageConfig
	}
	return nil
}

// Averager folds spectra of one size. Buffers are allocated by NewAverager;
// Push allocates nothing.
type Averager struct {
	cfg     AverageConfig
	state   []float32
	folded  int
	out     []float32
	outDB   []float32
	scratch []float32
}

// NewAverager returns an averager for spectra of size bins.
func NewAverager(cfg AverageConfig, size int) (*Averager, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Averager{cfg: cfg, state: make([]float32, size), out: make([]float32, size),
		outDB: make([]float32, size), scratch: make([]float32, size)}, nil
}

// SetConfig changes the mode/parameters and drops what was accumulated.
func (a *Averager) SetConfig(cfg AverageConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	a.cfg, a.folded = cfg, 0
	return nil
}

// Reset forgets what was accumulated (a break in the samples).
func (a *Averager) Reset() { a.folded = 0 }

// Push folds one spectrum of linear power in; dtS is the time since the
// previous spectrum (exponential mode). It returns the averaged levels in
// dBFS (floored at DBFSFloor) and the noise floor, and ok=false while a block
// is still filling or when power has the wrong size. The returned slice is
// owned by the averager and valid until the next Push.
func (a *Averager) Push(power []float32, dtS float64) (dbfs []float32, floor float32, ok bool) {
	if len(power) != len(a.state) {
		return nil, 0, false
	}
	switch a.cfg.Mode {
	case AverageBlock:
		if a.folded == 0 {
			copy(a.state, power)
		} else {
			for i, p := range power {
				a.state[i] += p
			}
		}
		a.folded++
		if a.folded < a.cfg.Count {
			return nil, 0, false
		}
		scale := 1 / float32(a.folded)
		for i, s := range a.state {
			a.out[i] = s * scale
		}
		a.folded = 0
	case AverageExponential:
		if a.folded == 0 {
			copy(a.state, power)
		} else {
			alpha := float32(1 - math.Exp(-max(dtS, 0)/(float64(a.cfg.TauMs)/1000)))
			for i, p := range power {
				a.state[i] += alpha * (p - a.state[i])
			}
		}
		a.folded = min(a.folded+1, math.MaxInt32)
		copy(a.out, a.state)
	default:
		copy(a.out, power)
	}
	ToDBFS(a.outDB, a.out)
	return a.outDB, NoiseFloor(a.outDB, a.scratch), true
}
