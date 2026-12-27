package spyserver

import (
	"fmt"
	"strconv"

	"github.com/jmceara/fd-sdr/driver"
)

var _ driver.Configurable = (*Device)(nil)

// Settings lists the server's gain index, when the server has a gain table (read only when another
// client controls it).
func (d *Device) Settings() ([]driver.SettingInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.info.MaxGainIndex == 0 {
		return nil, nil
	}
	s := driver.GainIndexSetting("Gain index", d.gain, int(d.info.MaxGainIndex))
	s.ReadOnly = !d.sync.CanControl
	return []driver.SettingInfo{s}, nil
}

// SetSetting writes the gain index.
func (d *Device) SetSetting(key, value string) error {
	if key != driver.SettingGainIndex {
		return driver.UnknownSetting(key)
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return fmt.Errorf("spyserver: %s: %w", key, err)
	}
	return d.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: n})
}

// GainElements returns nil: the protocol has no gains in dB.
func (d *Device) GainElements(bool) ([]driver.GainElement, error) { return nil, nil }

// SetGainElement reports that there are no stages.
func (d *Device) SetGainElement(bool, string, float64) error {
	return driver.Unavailable("spyserver has no per-stage gains")
}

// AntennaPorts returns nil.
func (d *Device) AntennaPorts(bool) []string { return nil }

// BandwidthRanges returns nil: the bandwidth follows the sample rate.
func (d *Device) BandwidthRanges(bool) []driver.BandwidthRange { return nil }

// SetBandwidth reports that the bandwidth follows the sample rate.
func (d *Device) SetBandwidth(bool, float64) error {
	return driver.Unavailable("spyserver cannot set the filter bandwidth")
}
