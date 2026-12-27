// Ported from SatWebReceiver crates/swr-sdr-hal/src/drivers/rtlsdr/capabilities.rs (relicensed under Apache-2.0 by its author).

package rtlsdr

import (
	"math"
	"sort"

	"github.com/jmceara/fd-sdr/driver"
)

// Sample-rate ranges the librtlsdr resampler accepts: (225 kHz, 300 kHz] and
// (900 kHz, 3.2 MHz]; the header warns that samples may be lost above 2.4 MS/s.
const (
	rateLowMin  = 225001
	rateLowMax  = 300000
	rateHighMin = 900001
	rateHighMax = 3200000
	// DefaultRate is the preferred rate (exact 16 kHz channel rate with the
	// the channelizer).
	DefaultRate = 2048000
)

// commonRates are offered as the discrete list; any rate inside the two
// ranges is accepted by SetSampleRate.
var commonRates = []int{250000, 1024000, 1536000, 1792000, 1920000, 2048000, 2400000, 2560000, 2880000, 3200000}

func validRate(r int) bool {
	return (r >= rateLowMin && r <= rateLowMax) || (r >= rateHighMin && r <= rateHighMax)
}

// freqRange of the normal input per tuner: the R820T/R828D 500 kHz – 1766 MHz
// (RTL-SDR Blog V3 datasheet; below 24 MHz the Blog library switches to
// Q-branch sampling on its own); other tuners: the range of the uint32 call.
func freqRange(tuner int32, direct int32) (int64, int64) {
	if direct != 0 {
		return 0, 28800000 // DDC frequency of a sampling input
	}
	switch tuner {
	case tunerR820T, tunerR828D:
		return 500000, 1766000000
	}
	return 1, math.MaxUint32
}

// gainTable returns the tuner gains in dB, sorted and de-duplicated, or nil
// for tuners whose table is the library's placeholder (FC2580, unknown).
func gainTable(tuner int32, tenths []int32) []float64 {
	if tuner == tunerFC2580 || tuner == tunerUnknown || len(tenths) == 0 {
		return nil
	}
	out := make([]float64, 0, len(tenths))
	for _, g := range tenths {
		out = append(out, float64(g)/10)
	}
	sort.Float64s(out)
	k := 0
	for i, v := range out {
		if i == 0 || v != out[k-1] {
			out[k] = v
			k++
		}
	}
	return out[:k]
}

// nearestTenths snaps a dB request to the closest table entry (tenths of dB).
func nearestTenths(table []float64, db float64) int32 {
	best := table[0]
	for _, v := range table[1:] {
		if math.Abs(v-db) < math.Abs(best-db) {
			best = v
		}
	}
	return int32(math.Round(best * 10))
}

// offsetTuningAllowed: librtlsdr refuses it for the R82xx tuners (and the Blog
// library toggles the bias-tee instead), so it is never called for them.
func offsetTuningAllowed(tuner int32) bool {
	return tuner != tunerR820T && tuner != tunerR828D && tuner != tunerUnknown
}

func (d *Device) capabilities() driver.Capabilities {
	lo, hi := freqRange(d.tuner, d.direct)
	gains := d.gains
	if d.direct != 0 {
		gains = nil // the tuner is out of the path
	}
	return driver.Capabilities{
		SampleRates:   append([]int(nil), commonRates...),
		RateMin:       rateLowMin,
		RateMax:       rateHighMax,
		FreqMinHz:     lo,
		FreqMaxHz:     hi,
		Formats:       []driver.Format{driver.FormatCU8},
		GainsDB:       append([]float64(nil), gains...),
		AutoGain:      len(gains) > 0,
		BiasTee:       d.lib.hasBiasTee(),
		BiasTeeLocked: d.biasForced,
		PPM:           true,
		PPMLimit:      1000,
		DirectSample:  true,
	}
}
