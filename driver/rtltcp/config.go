package rtltcp

import (
	"fmt"
	"strconv"

	"github.com/jmceara/fd-sdr/driver"
)

var _ driver.Configurable = (*Device)(nil)

// Settings lists what the protocol can switch, with the values this client last sent: the server reports none.
func (d *Device) Settings() ([]driver.SettingInfo, error) {
	steps := int(d.Greeting().GainCount)
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []driver.SettingInfo{
		driver.BoolSetting(driver.SettingRTLAGC, "RTL AGC", d.st.agc),
		driver.DirectSamplingSetting(d.st.direct),
		driver.BoolSetting(driver.SettingOffsetTuning, "Offset tuning", d.st.offset),
	}
	if steps > 0 { // the server says how many gains its tuner has, not their values
		index := 0
		if d.st.gainSet && d.st.gain.Mode == driver.GainIndex {
			index = d.st.gain.Index
		}
		out = append(out, driver.GainIndexSetting("Gain step", index, steps-1))
	}
	return out, nil
}

// SetSetting sends one of the settings that Settings lists.
func (d *Device) SetSetting(key, value string) error {
	if key == driver.SettingDirectSampling {
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("rtltcp: %s: %w", key, err)
		}
		return d.SetDirectSampling(n)
	}
	if key == driver.SettingGainIndex {
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("rtltcp: %s: %w", key, err)
		}
		return d.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: n})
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
		return fmt.Errorf("rtltcp: %s: %w", key, err)
	}
	return set(on)
}

// GainElements returns nil: the protocol reports how many gain steps there are, not their values.
func (d *Device) GainElements(bool) ([]driver.GainElement, error) { return nil, nil }

// SetGainElement reports that there are no stages.
func (d *Device) SetGainElement(bool, string, float64) error {
	return driver.Unavailable("rtl_tcp has no per-stage gains")
}

// AntennaPorts returns nil.
func (d *Device) AntennaPorts(bool) []string { return nil }

// BandwidthRanges returns nil: the protocol has no filter command.
func (d *Device) BandwidthRanges(bool) []driver.BandwidthRange { return nil }

// SetBandwidth reports that the protocol has no filter command.
func (d *Device) SetBandwidth(bool, float64) error {
	return driver.Unavailable("rtl_tcp cannot set the filter bandwidth")
}
