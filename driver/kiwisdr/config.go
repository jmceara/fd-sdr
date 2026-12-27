package kiwisdr

import (
	"fmt"
	"strconv"

	"github.com/jmceara/fd-sdr/driver"
)

var _ driver.Configurable = (*Device)(nil)

const stageGain = "GAIN"

// Settings lists the server's AGC for this connection.
func (d *Device) Settings() ([]driver.SettingInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return []driver.SettingInfo{driver.BoolSetting(driver.SettingAGC, "AGC", d.auto)}, nil
}

// SetSetting switches the AGC; off, the last manual gain applies.
func (d *Device) SetSetting(key, value string) error {
	if key != driver.SettingAGC {
		return driver.UnknownSetting(key)
	}
	on, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("kiwisdr: %s: %w", key, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.auto = on
	return d.commandLocked(cmdGain(d.auto, d.gain))
}

// GainElements lists the one manual gain.
func (d *Device) GainElements(tx bool) ([]driver.GainElement, error) {
	if tx {
		return nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return []driver.GainElement{{Name: stageGain, Max: MaxGainDB, Step: 1, Value: float64(d.gain)}}, nil
}

// SetGainElement sets the manual gain, switching the AGC off.
func (d *Device) SetGainElement(tx bool, name string, db float64) error {
	if tx || name != stageGain {
		return driver.Unavailable("a KiwiSDR has one gain, " + stageGain)
	}
	return d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: db})
}

// AntennaPorts returns nil.
func (d *Device) AntennaPorts(bool) []string { return nil }

// BandwidthRanges returns nil.
func (d *Device) BandwidthRanges(bool) []driver.BandwidthRange { return nil }

// SetBandwidth reports that the server chooses it.
func (d *Device) SetBandwidth(bool, float64) error {
	return driver.Unavailable("a KiwiSDR cannot set the filter bandwidth")
}
