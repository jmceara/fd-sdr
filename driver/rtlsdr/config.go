package rtlsdr

import (
	"fmt"
	"math"
	"strconv"

	"github.com/jmceara/fd-sdr/driver"
)

var _ driver.Configurable = (*Device)(nil)

// stageTuner is the one gain stage of an RTL-SDR.
const stageTuner = "TUNER"

// The filter widths librtlsdr's tuners offer lie in this range; 0 lets the library choose from the sample rate.
const bandwidthMin, bandwidthMax = 290_000, 8_000_000

// Settings lists the RTL2832 AGC, the input and, where the tuner has it, offset tuning.
func (d *Device) Settings() ([]driver.SettingInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errClosed
	}
	out := []driver.SettingInfo{
		driver.BoolSetting(driver.SettingRTLAGC, "RTL AGC", d.opts.RTLAGC),
		driver.DirectSamplingSetting(int(d.direct)),
	}
	if offsetTuningAllowed(d.tuner) {
		out = append(out, driver.BoolSetting(driver.SettingOffsetTuning, "Offset tuning", d.offsetOn))
	}
	return out, nil
}

// SetSetting writes one of the settings that Settings lists.
func (d *Device) SetSetting(key, value string) error {
	if key == driver.SettingDirectSampling {
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("rtlsdr: %s: %w", key, err)
		}
		return d.SetDirectSampling(n)
	}
	var set func(bool) error
	switch key {
	case driver.SettingRTLAGC:
		set = d.SetRTLAGC
	case driver.SettingOffsetTuning:
		set = d.SetOffsetTuning
	default:
		return driver.UnknownSetting(key)
	}
	on, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("rtlsdr: %s: %w", key, err)
	}
	return set(on)
}

// GainElements lists the tuner gain; none on a direct sampling input, and none for transmission.
func (d *Device) GainElements(tx bool) ([]driver.GainElement, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errClosed
	}
	if tx || d.direct != 0 || len(d.gains) == 0 {
		return nil, nil
	}
	e := driver.GainElement{Name: stageTuner, Min: d.gains[0], Max: d.gains[len(d.gains)-1], Value: d.gains[0], Values: append([]float64(nil), d.gains...)}
	if d.gainSet && d.gain.Mode == driver.GainDB {
		e.Value = float64(nearestTenths(d.gains, d.gain.DB)) / 10
	}
	return []driver.GainElement{e}, nil
}

// SetGainElement sets the tuner gain in dB, switching its AGC off.
func (d *Device) SetGainElement(tx bool, name string, db float64) error {
	if tx || name != stageTuner {
		return driver.Unavailable("rtlsdr: the only gain stage is " + stageTuner + " (receive)")
	}
	return d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: db})
}

// AntennaPorts returns nil: a dongle has one input.
func (d *Device) AntennaPorts(bool) []string { return nil }

// BandwidthRanges lists the tuner filter's range, when the library can set it.
func (d *Device) BandwidthRanges(tx bool) []driver.BandwidthRange {
	d.mu.Lock()
	defer d.mu.Unlock()
	if tx || d.closed || d.tuner == tunerUnknown || !d.lib.hasTunerBandwidth() {
		return nil
	}
	return []driver.BandwidthRange{{Min: bandwidthMin, Max: bandwidthMax}}
}

// SetBandwidth sets the tuner filter in Hz; 0 is automatic.
func (d *Device) SetBandwidth(tx bool, hz float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if tx || d.tuner == tunerUnknown || !d.lib.hasTunerBandwidth() {
		return driver.Unavailable("rtlsdr: this unit or library cannot set the tuner filter")
	}
	if !(hz == 0 || (hz >= bandwidthMin && hz <= bandwidthMax)) {
		return fmt.Errorf("rtlsdr: bandwidth %g Hz outside %d–%d", hz, bandwidthMin, bandwidthMax)
	}
	if code := d.lib.setTunerBandwidth(d.h, uint32(math.Round(hz))); code != 0 {
		return codeErr("rtlsdr_set_tuner_bandwidth", code)
	}
	return nil
}
