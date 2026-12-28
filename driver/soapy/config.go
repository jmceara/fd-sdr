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
	if ports := e.antennaNames(d.h, false); len(ports) > 1 {
		si := driver.SettingInfo{Key: driver.SettingAntenna, Name: "Antenna", Value: d.antenna}
		for _, p := range ports {
			si.Options = append(si.Options, driver.SettingOption{Value: p, Name: p})
		}
		out = append(out, si)
	}
	if c, ok := d.lib.(correctionLib); ok {
		for _, k := range corrections {
			if c.hasCorrection(d.h, k.kind) {
				out = append(out, driver.BoolSetting(k.key, k.name, c.correction(d.h, k.kind)))
			}
		}
	}
	return out, nil
}

// SetSetting writes one module setting by key (the keys Settings lists).
func (d *Device) SetSetting(key, value string) error {
	for _, k := range corrections {
		if k.key == key {
			return d.setCorrection(k.kind, key, value)
		}
	}
	if key == driver.SettingAntenna {
		return d.SetAntenna(value)
	}
	return d.WriteSetting(key, value)
}

// corrections are the receive corrections SoapySDR has calls of its own for.
var corrections = []struct {
	kind      correctionKind
	key, name string
}{
	{dcOffset, driver.SettingDCOffsetAuto, "DC offset removal"},
	{iqBalance, driver.SettingIQBalanceAuto, "IQ balance correction"},
}

func (d *Device) setCorrection(kind correctionKind, key, value string) error {
	on, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("soapy: %s: %w", key, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	c, ok := d.lib.(correctionLib)
	if !ok || !c.hasCorrection(d.h, kind) {
		return driver.Unavailable("soapy: the module has no " + key)
	}
	if code := c.setCorrection(d.h, kind, on); code != 0 {
		return d.codeErr(key, code)
	}
	return nil
}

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

// autoWidth is what 0 means for one side. A module whose range begins at 0 chooses by itself; to the others 0 is
// no width: SoapyHackRF took its narrowest filter, whatever the rate, and SoapyLMS7 kept the last one.
func (d *Device) autoWidth(e extLib, tx bool) float64 {
	var ranges []driver.BandwidthRange
	for _, r := range e.bandwidthRanges(d.h, tx) {
		if r[0] <= 0 {
			return 0
		}
		ranges = append(ranges, driver.BandwidthRange{Min: r[0], Max: r[1], Step: r[2]})
	}
	return driver.FitBandwidth(ranges, float64(d.rate), float64(d.rate))
}

// Bandwidth implements driver.BandwidthReader: the receive filter that was set last, 0 before that.
func (d *Device) Bandwidth() float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.width
}

// SetBandwidth sets the analogue filter bandwidth in Hz; 0 = automatic, by the sample rate.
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
	auto := hz <= 0
	if auto {
		hz = d.autoWidth(e, tx)
	}
	if code := e.setBandwidth(d.h, tx, hz); code != 0 {
		return fmt.Errorf("soapy: setBandwidth(%s %s Hz) returned %d: %s", side(tx), strconv.FormatFloat(hz, 'f', 0, 64), code, d.lib.lastError())
	}
	if !tx {
		d.width, d.widthAuto = hz, auto
	}
	return nil
}

func side(tx bool) string {
	if tx {
		return "TX"
	}
	return "RX"
}
