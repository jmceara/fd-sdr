package airspyhf

import (
	"fmt"
	"strconv"

	"github.com/jmceara/fd-sdr/driver"
)

var _ driver.Configurable = (*Device)(nil)

// Settings lists the AGC and its threshold. The frequency calibration is SetPPM.
func (d *Device) Settings() ([]driver.SettingInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return nil, err
	}
	return []driver.SettingInfo{
		driver.BoolSetting(driver.SettingAGC, "AGC", d.agc),
		driver.BoolSetting(driver.SettingAGCThreshold, "AGC high threshold", d.opts.AGCThresholdHigh),
	}, nil
}

// SetSetting writes one of the settings that Settings lists.
func (d *Device) SetSetting(key, value string) error {
	if key != driver.SettingAGC && key != driver.SettingAGCThreshold {
		return driver.UnknownSetting(key)
	}
	on, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("airspyhf: %s: %w", key, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	set, state, call := d.lib.setAGC, &d.agc, "airspyhf_set_hf_agc"
	if key == driver.SettingAGCThreshold {
		set, state, call = d.lib.setAGCThreshold, &d.opts.AGCThresholdHigh, "airspyhf_set_hf_agc_threshold"
	}
	if code := set(d.h, on); code != rcSuccess {
		return codeErr(call, code)
	}
	*state = on
	return nil
}

// GainElements lists the attenuator and the preamplifier. ATT is attenuation: more dB is less gain.
func (d *Device) GainElements(tx bool) ([]driver.GainElement, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil || tx {
		return nil, err
	}
	lna := 0.0
	if d.lna {
		lna = lnaDB
	}
	return []driver.GainElement{
		{Name: StageATT, Max: attMaxDB, Step: attStepDB, Value: d.att},
		{Name: StageLNA, Max: lnaDB, Step: lnaDB, Value: lna},
	}, nil
}

// SetGainElement sets one stage; the attenuator switches the AGC off.
func (d *Device) SetGainElement(tx bool, name string, db float64) error {
	if tx {
		return driver.Unavailable("airspyhf: the radio does not transmit")
	}
	return d.SetGain(driver.GainSpec{Mode: driver.GainStages, Stages: map[string]float64{name: db}})
}

// AntennaPorts returns nil.
func (d *Device) AntennaPorts(bool) []string { return nil }

// BandwidthRanges returns nil: the filters follow the sample rate.
func (d *Device) BandwidthRanges(bool) []driver.BandwidthRange { return nil }

// SetBandwidth reports that the filters follow the sample rate.
func (d *Device) SetBandwidth(bool, float64) error {
	return driver.Unavailable("airspyhf: the filter bandwidth cannot be set")
}
