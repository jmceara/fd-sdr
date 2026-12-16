package remote

import "github.com/jmceara/fd-sdr/driver"

// DefaultRate is the stream assumed when neither the caller nor the driver names one (2.048 MS/s).
const DefaultRate = 2_048_000

// Mbps is the network traffic of a stream of rate samples/s in format f, in megabits per second
// (2.048 MS/s in cu8 ≈ 32.8 Mbit/s; cs16 doubles it).
func Mbps(rate int, f driver.Format) float64 {
	return float64(rate) * float64(f.BytesPerSample()) * 8 / 1e6
}

// SmallestCovering is the smallest of rates that is at least want, or the largest when none is; 0 for
// an empty list. A SpyServer's decimation stages are chosen this way: the lightest stream that still
// covers the window.
func SmallestCovering(rates []int, want int) int {
	best, top := 0, 0
	for _, r := range rates {
		if r > top {
			top = r
		}
		if r >= want && (best == 0 || r < best) {
			best = r
		}
	}
	if best == 0 {
		return top
	}
	return best
}

// SpanHz is the band a stream of rate samples/s can show, limited by the receiver's own maximum.
func SpanHz(rate int, c driver.Capabilities) int {
	if c.MaxSpanHz > 0 && c.MaxSpanHz < rate {
		return c.MaxSpanHz
	}
	return rate
}
