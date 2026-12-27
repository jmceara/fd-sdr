// Package cwrx receives Morse code from complex baseband samples: it mixes the tone to DC, measures the keyed
// envelope and decodes the letters, estimating the speed from the signal itself.
package cwrx

import (
	"math"
	"sort"
	"strings"

	"github.com/jmceara/fd-sdr/txkit"
)

// Envelope mixes the tone at toneHz (relative to the centre) down to DC and averages `step` samples at a time, giving
// the keyed envelope: one value per step. rate is the sample rate in Hz.
func Envelope(x []complex64, rate, toneHz float64, step int) []float64 {
	if step < 1 {
		step = 1
	}
	env := make([]float64, 0, len(x)/step)
	for off := 0; off+step <= len(x); off += step {
		var sum complex128
		for i := 0; i < step; i++ {
			ph := -2 * math.Pi * toneHz * float64(off+i) / rate
			sum += complex128(x[off+i]) * complex(math.Cos(ph), math.Sin(ph))
		}
		env = append(env, math.Hypot(real(sum), imag(sum))/float64(step))
	}
	return env
}

// Result is a decoded transmission.
type Result struct {
	Text string
	// WPM is the speed estimated from the signal (PARIS standard).
	WPM float64
	// Marks is how many keyed elements were found.
	Marks int
}

var reverse = func() map[string]rune {
	m := map[string]rune{}
	for r := rune(0); r < 128; r++ {
		if c := txkit.Morse(r); c != "" {
			m[c] = r
		}
	}
	return m
}()

// Decode turns an envelope (stepSeconds of signal per value) into text. The threshold is half way between the quiet and
// the loud level; the dot length is the median of the short marks (marks shorter than twice the shortest are dots). An
// unknown pattern is decoded as '?'. An envelope with no signal gives an empty text.
func Decode(env []float64, stepSeconds float64) Result {
	if len(env) < 4 {
		return Result{}
	}
	sorted := append([]float64(nil), env...)
	sort.Float64s(sorted)
	lo, q1, hi := sorted[len(sorted)/20], sorted[len(sorted)/4], sorted[len(sorted)-1-len(sorted)/50]
	if hi < 5*q1 || hi <= 0 { // keyed Morse has a quiet quarter far below its loud level; noise does not
		return Result{}
	}
	thr := (lo + hi) / 2
	type run struct {
		on bool
		n  int
	}
	var runs []run
	for i, v := range env {
		on := v > thr
		if i > 0 && runs[len(runs)-1].on == on {
			runs[len(runs)-1].n++
		} else {
			runs = append(runs, run{on, 1})
		}
	}
	var marks []int
	for _, r := range runs {
		if r.on {
			marks = append(marks, r.n)
		}
	}
	if len(marks) == 0 {
		return Result{}
	}
	s := append([]int(nil), marks...)
	sort.Ints(s)
	short := s[0]
	var dots []int
	for _, m := range s {
		if float64(m) < 2*float64(short) {
			dots = append(dots, m)
		}
	}
	// A mark is a little shorter than its nominal length and a gap a little longer (the keying edges): the dot is the
	// mean of the typical short mark and the typical one-dot gap.
	var offs []int
	for _, r := range runs[1 : len(runs)-1] {
		if !r.on {
			offs = append(offs, r.n)
		}
	}
	dot := float64(dots[len(dots)/2])
	if len(offs) > 0 {
		sort.Ints(offs)
		var g []int
		for _, o := range offs {
			if float64(o) < 2*float64(offs[0]) {
				g = append(g, o)
			}
		}
		dot = (dot + float64(g[len(g)/2])) / 2
	}
	var out []rune
	cur := ""
	endLetter := func() {
		if cur != "" {
			if r, ok := reverse[cur]; ok {
				out = append(out, r)
			} else {
				out = append(out, '?')
			}
			cur = ""
		}
	}
	started := false
	for _, r := range runs {
		u := float64(r.n) / dot
		switch {
		case r.on:
			started = true
			if u > 2 {
				cur += "-"
			} else {
				cur += "."
			}
		case !started:
		case u > 5:
			endLetter()
			out = append(out, ' ')
		case u > 2:
			endLetter()
		}
	}
	endLetter()
	return Result{Text: strings.TrimSpace(string(out)), WPM: 1.2 / (dot * stepSeconds), Marks: len(marks)}
}
