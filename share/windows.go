package share

import "slices"

// Window is one tuning and the frequencies it carries.
type Window struct {
	Center int64
	Freqs  []int64
}

// Group splits frequencies into the fewest windows that reach halfSpan on each side of their centres, in frequency
// order, for a receiver that has to take turns between them. Each centre is kept at least keepOff away from every
// frequency of its window when there is room for it: the receiver's own offset (DC) sits at the centre.
func Group(freqsHz []int64, halfSpan, keepOff int64) []Window {
	if len(freqsHz) == 0 || halfSpan <= 0 {
		return nil
	}
	f := slices.Clone(freqsHz)
	slices.Sort(f)
	var out []Window
	for i := 0; i < len(f); {
		j := i + 1
		for j < len(f) && f[j]-f[i] <= 2*halfSpan {
			j++
		}
		in := f[i:j]
		out = append(out, Window{Center: centreOf(in, halfSpan, keepOff), Freqs: in})
		i = j
	}
	return out
}

// centreOf is the centre nearest the middle of the sorted frequencies that keeps them all within halfSpan and none
// closer than keepOff; the middle itself when there is no such place.
func centreOf(f []int64, halfSpan, keepOff int64) int64 {
	lo, hi := f[0], f[len(f)-1]
	mid := (lo + hi) / 2
	clear := func(c int64) bool {
		for _, x := range f {
			if x-c < keepOff && c-x < keepOff {
				return false
			}
		}
		return true
	}
	if clear(mid) {
		return mid
	}
	best, found := mid, false
	for _, x := range f {
		for _, c := range []int64{x - keepOff, x + keepOff} {
			if hi-c > halfSpan || c-lo > halfSpan || !clear(c) {
				continue
			}
			if !found || max(c-mid, mid-c) < max(best-mid, mid-best) {
				best, found = c, true
			}
		}
	}
	return best
}
