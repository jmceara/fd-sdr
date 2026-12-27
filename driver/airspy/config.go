package airspy

import (
	"fmt"
	"strconv"

	"github.com/jmceara/fd-sdr/driver"
)

var _ driver.Configurable = (*Device)(nil)

// presetLast is the last linearity or sensitivity preset.
const presetLast = 21

// Settings lists the two automatic gain loops.
func (d *Device) Settings() ([]driver.SettingInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return nil, err
	}
	return []driver.SettingInfo{
		driver.BoolSetting(driver.SettingLNAAGC, "LNA AGC", d.lnaAGC),
		driver.BoolSetting(driver.SettingMixerAGC, "Mixer AGC", d.mixerAGC),
		driver.GainIndexSetting("Gain preset", d.preset, presetLast),
	}, nil
}

// SetSetting switches one AGC; switching it off puts the stage's last manual gain back.
func (d *Device) SetSetting(key, value string) error {
	if key == driver.SettingGainIndex {
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("airspy: %s: %w", key, err)
		}
		return d.SetGain(driver.GainSpec{Mode: driver.GainIndex, Index: n})
	}
	if key != driver.SettingLNAAGC && key != driver.SettingMixerAGC {
		return driver.UnknownSetting(key)
	}
	on, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("airspy: %s: %w", key, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	agc, gain, state, stage := d.lib.setLNAAGC, d.lib.setLNAGain, &d.lnaAGC, 0
	if key == driver.SettingMixerAGC {
		agc, gain, state, stage = d.lib.setMixerAGC, d.lib.setMixerGain, &d.mixerAGC, 1
	}
	if code := agc(d.h, on); code != rcSuccess {
		return codeErr("airspy_set_"+key, code)
	}
	*state = on
	if !on {
		if code := gain(d.h, d.stages[stage]); code != rcSuccess {
			return codeErr("airspy_set_gain", code)
		}
	}
	return nil
}

// GainElements lists LNA, MIX and VGA; their values are library indexes, about 1 dB apart.
func (d *Device) GainElements(tx bool) ([]driver.GainElement, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil || tx {
		return nil, err
	}
	var out []driver.GainElement
	for i, name := range []string{StageLNA, StageMixer, StageVGA} {
		_, most := stageIndex(name)
		out = append(out, driver.GainElement{Name: name, Max: float64(most), Step: 1, Value: float64(d.stages[i])})
	}
	return out, nil
}

// SetGainElement sets one stage, switching both AGCs off.
func (d *Device) SetGainElement(tx bool, name string, db float64) error {
	if tx {
		return driver.Unavailable("airspy: the radio does not transmit")
	}
	return d.SetGain(driver.GainSpec{Mode: driver.GainStages, Stages: map[string]float64{name: db}})
}

// AntennaPorts returns nil: there is one input.
func (d *Device) AntennaPorts(bool) []string { return nil }

// BandwidthRanges returns nil: the filters follow the sample rate.
func (d *Device) BandwidthRanges(bool) []driver.BandwidthRange { return nil }

// SetBandwidth reports that the filters follow the sample rate.
func (d *Device) SetBandwidth(bool, float64) error {
	return driver.Unavailable("airspy: the filter bandwidth cannot be set")
}
