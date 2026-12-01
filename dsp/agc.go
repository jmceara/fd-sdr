// Ported from SatWebReceiver crates/swr-dsp/src/demod/agc.rs (relicensed under Apache-2.0 by its author).

package dsp

import "math"

// AGCGroup is the number of samples per gain update.
const AGCGroup = 8

// AGCConfig configures an AGC.
type AGCConfig struct {
	Target  float32 // output mean magnitude, full scale 1.0, in (0, 1]
	AttackS float64 // time constant when the level rises, seconds
	DecayS  float64 // time constant when the level falls, seconds
	MinGain float32 // smallest linear gain, > 0
	MaxGain float32 // largest linear gain, ≥ MinGain
}

// DefaultAGCConfig is target 1.0, attack and decay 10 ms, gain −60..+60 dB.
var DefaultAGCConfig = AGCConfig{Target: 1, AttackS: 0.01, DecayS: 0.01, MinGain: 1e-3, MaxGain: 1e3}

// AGC makes the output mean magnitude follow a target. Samples are taken in
// groups of AGCGroup counted from the start of the stream: a level estimate L
// tracks the mean magnitude m of each group, L += a·(m − L), with a the attack
// coefficient when m > L and the decay coefficient otherwise
// (a = 1 − e^(−G/(τ·fs))). The gain of a group is target/L from the groups
// before it, bounded to [MinGain, MaxGain]; the first sample seeds the level.
// One division per group instead of per sample; the output does not depend on
// how the stream is split into calls.
type AGC struct {
	cfg    AGCConfig
	attack float32
	decay  float32
	level  float32
	primed bool
	gain   float32
	index  int
	mags   [AGCGroup]float32
}

func agcCoefficient(sampleRate, tau float64) (float32, bool) {
	s := tau * sampleRate
	if math.IsNaN(s) || math.IsInf(s, 0) || s < 1 {
		return 0, false
	}
	return float32(1 - math.Exp(-AGCGroup/s)), true
}

// NewAGC returns an AGC at sampleRate samples/s.
func NewAGC(sampleRate float64, c AGCConfig) (*AGC, error) {
	if !(sampleRate > 0) || math.IsInf(sampleRate, 0) {
		return nil, ErrInvalidParameter
	}
	if !(c.Target > 0 && c.Target <= 1) || !(c.MinGain > 0 && c.MinGain <= c.MaxGain) ||
		math.IsInf(float64(c.MaxGain), 0) {
		return nil, ErrInvalidParameter
	}
	at, ok1 := agcCoefficient(sampleRate, c.AttackS)
	de, ok2 := agcCoefficient(sampleRate, c.DecayS)
	if !ok1 || !ok2 {
		return nil, ErrInvalidParameter
	}
	return &AGC{cfg: c, attack: at, decay: de, gain: c.MaxGain}, nil
}

func (g *AGC) gainOf(level float32) float32 {
	if level > 0 {
		return min(max(g.cfg.Target/level, g.cfg.MinGain), g.cfg.MaxGain)
	}
	return g.cfg.MaxGain
}

// Gain returns the gain applied to the current group.
func (g *AGC) Gain() float32 { return g.gain }

// Level returns the current level estimate.
func (g *AGC) Level() float32 { return g.level }

// Reset forgets the level; the next sample seeds it.
func (g *AGC) Reset() {
	g.level, g.primed, g.gain, g.index = 0, false, g.cfg.MaxGain, 0
}

func cabs(x complex64) float32 {
	r, i := real(x), imag(x)
	return float32(math.Sqrt(float64(r*r + i*i)))
}

// Process applies the gain to src into dst (dst may alias src) and returns
// min(len(dst), len(src)).
func (g *AGC) Process(dst, src []complex64) int {
	n := min(len(dst), len(src))
	if n == 0 {
		return 0
	}
	if !g.primed {
		g.level = cabs(src[0])
		g.gain = g.gainOf(g.level)
		g.primed = true
	}
	for k, x := range src[:n] {
		g.mags[g.index] = cabs(x)
		dst[k] = complex(real(x)*g.gain, imag(x)*g.gain)
		g.index++
		if g.index == AGCGroup {
			m := g.mags
			mean := ((m[0] + m[1]) + (m[2] + m[3]) + ((m[4] + m[5]) + (m[6] + m[7]))) * (1.0 / AGCGroup)
			rate := g.decay
			if mean > g.level {
				rate = g.attack
			}
			g.level += rate * (mean - g.level)
			g.gain = g.gainOf(g.level)
			g.index = 0
		}
	}
	return n
}
