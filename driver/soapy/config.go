package soapy

import (
	"fmt"
	"strconv"

	"github.com/jmceara/fd-sdr/driver"
)

var _ driver.Configurable = (*Device)(nil)

func (d *Device) extLib() (extLib, error) {
	if e, ok := d.lib.(extLib); ok && e.ext() {
		return e, nil
	}
	return nil, driver.Unavailable("soapy: this SoapySDR library does not describe the radio's settings")
}

// Settings lists every setting the module offers, with the current values read back from the radio.
func (d *Device) Settings() ([]driver.SettingInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return nil, err
	}
	e, err := d.extLib()
	if err != nil {
		return nil, err
	}
	var out []driver.SettingInfo
	for _, s := range e.settingInfos(d.h) {
		si := driver.SettingInfo{Key: s.key, Name: s.name, Description: s.desc, Units: s.units, Value: s.value}
		if v := d.lib.readSetting(d.h, s.key); v != "" {
			si.Value = v
		}
		switch s.kind {
		case 0:
			si.Kind = driver.SettingBool
		case 1:
			si.Kind = driver.SettingInt
		case 2:
			si.Kind = driver.SettingFloat
		default:
			si.Kind = driver.SettingString
		}
		if s.max > s.min {
			si.HasRange, si.Min, si.Max, si.Step = true, s.min, s.max, s.step
		}
		for i, o := range s.options {
			opt := driver.SettingOption{Value: o, Name: o}
			if i < len(s.optionNames) && s.optionNames[i] != "" {
				opt.Name = s.optionNames[i]
			}
			si.Options = append(si.Options, opt)
		}
		out = append(out, si)
	}
	return out, nil
}

// SetSetting writes one module setting by key (the keys Settings lists).
func (d *Device) SetSetting(key, value string) error { return d.WriteSetting(key, value) }

// GainElements lists the gain stages of one side with their ranges and current values.
func (d *Device) GainElements(tx bool) ([]driver.GainElement, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return nil, err
	}
	e, err := d.extLib()
	if err != nil {
		return nil, err
	}
	var out []driver.GainElement
	for _, n := range e.gainElementNames(d.h, tx) {
		lo, hi, st := e.gainElementRange(d.h, tx, n)
		out = append(out, driver.GainElement{Name: n, TX: tx, Min: lo, Max: hi, Step: st, Value: e.gainElementValue(d.h, tx, n)})
	}
	return out, nil
}

// SetGainElement sets one gain stage in dB.
func (d *Device) SetGainElement(tx bool, name string, db float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	e, err := d.extLib()
	if err != nil {
		return err
	}
	if !tx && d.tx.paused {
		return fmt.Errorf("%w: the radio is transmitting", driver.ErrBusy)
	}
	if !tx || !d.sharesWithRx() {
		if code := e.setGainElementDir(d.h, tx, name, db); code != 0 {
			return d.codeErr("setGainElement "+name, code)
		}
	}
	if tx {
		if d.tx.stages == nil {
			d.tx.stages = map[string]float64{}
		}
		d.tx.stages[name] = db
	}
	return nil
}

// AntennaPorts lists the antenna ports of one side.
func (d *Device) AntennaPorts(tx bool) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	if e, err := d.extLib(); err == nil {
		return e.antennaNames(d.h, tx)
	}
	return nil
}

// BandwidthRanges lists the filter bandwidths of one side.
func (d *Device) BandwidthRanges(tx bool) []driver.BandwidthRange {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	e, err := d.extLib()
	if err != nil {
		return nil
	}
	var out []driver.BandwidthRange
	for _, r := range e.bandwidthRanges(d.h, tx) {
		out = append(out, driver.BandwidthRange{Min: r[0], Max: r[1], Step: r[2]})
	}
	return out
}

// SetBandwidth sets the analogue filter bandwidth in Hz.
func (d *Device) SetBandwidth(tx bool, hz float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	e, err := d.extLib()
	if err != nil {
		return err
	}
	if code := e.setBandwidth(d.h, tx, hz); code != 0 {
		return fmt.Errorf("soapy: setBandwidth(%s %s Hz) returned %d: %s", side(tx), strconv.FormatFloat(hz, 'f', 0, 64), code, d.lib.lastError())
	}
	return nil
}

func side(tx bool) string {
	if tx {
		return "TX"
	}
	return "RX"
}
