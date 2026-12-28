package soapy

import (
	"errors"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

// extMock adds the description side to the mock library.
type extMock struct{ *mockLib }

func (extMock) ext() bool { return true }
func (extMock) settingInfos(handle) []settingInfo {
	return []settingInfo{
		{key: "biastee", name: "Bias tee", kind: 0, value: "false"},
		{key: "clock", name: "Clock", kind: 3, options: []string{"internal", "external"}, optionNames: []string{"Internal", "External"}},
		{key: "dc", name: "DC", kind: 2, min: 0, max: 10, step: 0.5, units: "dB"},
	}
}
func (extMock) gainElementNames(_ handle, tx bool) []string {
	if tx {
		return []string{"PAD"}
	}
	return []string{"LNA", "TIA", "PGA"}
}
func (extMock) gainElementRange(_ handle, tx bool, n string) (float64, float64, float64) {
	if n == "PAD" {
		return 0, 52, 1
	}
	return 0, 30, 1
}
func (extMock) gainElementValue(handle, bool, string) float64 { return 5 }
func (m extMock) setGainElementDir(_ handle, tx bool, n string, db float64) int32 {
	m.rec("elem %v %s %.0f", tx, n, db)
	return 0
}
func (extMock) antennaNames(_ handle, tx bool) []string {
	if tx {
		return []string{"BAND1", "BAND2"}
	}
	return []string{"LNAH", "LNAL", "LNAW"}
}
func (extMock) bandwidthRanges(handle, bool) [][3]float64 { return [][3]float64{{1.5e6, 130e6, 0}} }
func (m extMock) setBandwidth(_ handle, tx bool, hz float64) int32 {
	m.rec("bw %v %.0f", tx, hz)
	return 0
}

func TestConfigurableExposesEverythingTheRadioOffers(t *testing.T) {
	m := newMock()
	d, err := openWith(extMock{m}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var _ driver.Configurable = d

	st, err := d.Settings()
	if err != nil || len(st) != 4 {
		t.Fatalf("%v %v", st, err)
	}
	if st[0].Kind != driver.SettingBool || st[0].Value != "false" {
		t.Errorf("%+v", st[0])
	}
	if len(st[1].Options) != 2 || st[1].Options[1].Name != "External" || st[1].Options[1].Value != "external" {
		t.Errorf("%+v", st[1])
	}
	if !st[2].HasRange || st[2].Max != 10 || st[2].Units != "dB" || st[2].Kind != driver.SettingFloat {
		t.Errorf("%+v", st[2])
	}
	if err := d.SetSetting("biastee", "true"); err != nil {
		t.Fatal(err)
	}
	if v := m.readSetting(0, "biastee"); v != "true" {
		t.Errorf("setting not written: %q", v)
	}

	rx, _ := d.GainElements(false)
	tx, _ := d.GainElements(true)
	if len(rx) != 3 || rx[0].Name != "LNA" || rx[0].Max != 30 || rx[0].Value != 5 || rx[0].TX {
		t.Errorf("rx %+v", rx)
	}
	if len(tx) != 1 || tx[0].Name != "PAD" || tx[0].Max != 52 || !tx[0].TX {
		t.Errorf("tx %+v", tx)
	}
	if err := d.SetGainElement(true, "PAD", 12); err != nil {
		t.Fatal(err)
	}
	if len(d.AntennaPorts(false)) != 3 || len(d.AntennaPorts(true)) != 2 {
		t.Error("antenna ports")
	}
	if br := d.BandwidthRanges(false); len(br) != 1 || br[0].Max != 130e6 {
		t.Errorf("%+v", br)
	}
	if err := d.SetBandwidth(false, 5e6); err != nil {
		t.Fatal(err)
	}
	log := m.log()
	for _, want := range []string{"elem true PAD 12", "bw false 5000000"} {
		found := false
		for _, l := range log {
			found = found || l == want
		}
		if !found {
			t.Errorf("%q not in %v", want, log)
		}
	}
}

func TestConfigurableOnALibraryWithoutTheDescriptionSide(t *testing.T) {
	d, err := openWith(newMock(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Settings(); !errors.Is(err, driver.ErrUnavailable) {
		t.Errorf("got %v", err)
	}
	if d.AntennaPorts(false) != nil || d.BandwidthRanges(true) != nil {
		t.Error("expected nothing")
	}
}

type corrMock struct {
	extMock
	on map[correctionKind]bool
}

func (c corrMock) hasCorrection(_ handle, k correctionKind) bool { return k == dcOffset }
func (c corrMock) correction(_ handle, k correctionKind) bool    { return c.on[k] }
func (c corrMock) setCorrection(_ handle, k correctionKind, on bool) int32 {
	c.on[k] = on
	return 0
}

func TestDeviceCorrectionsAppearWhenTheModuleHasThem(t *testing.T) {
	d, err := openWith(corrMock{extMock{newMock()}, map[correctionKind]bool{}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.SetSetting(driver.SettingDCOffsetAuto, "true"); err != nil {
		t.Fatal(err)
	}
	st, err := d.Settings()
	if err != nil || len(st) != 5 || st[4].Key != driver.SettingDCOffsetAuto || st[4].Value != "true" {
		t.Fatalf("%+v %v", st, err)
	}
	if err := d.SetSetting(driver.SettingIQBalanceAuto, "true"); !errors.Is(err, driver.ErrUnavailable) {
		t.Error(err)
	}
}

func TestBiasTeeUnderTheModulesOwnName(t *testing.T) {
	m := newMock()
	m.settings = map[string]string{biasTeeHackRF: "false"}
	d, err := openWith(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.SetBiasTee(true); err != nil || m.readSetting(0, biasTeeHackRF) != "true" {
		t.Fatal(err)
	}
}

func TestBandwidthZeroFollowsTheRate(t *testing.T) {
	m := newMock()
	d, err := openWith(extMock{m}, Options{Rate: 4_000_000})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Bandwidth() != 0 {
		t.Error("a width that nobody set")
	}
	for _, step := range []struct {
		do   func() error
		want float64
	}{
		{func() error { return d.SetBandwidth(false, 2e6) }, 2e6},
		{func() error { return d.SetSampleRate(8_000_000) }, 2e6}, // Chosen by hand: it stays.
		{func() error { return d.SetBandwidth(false, 0) }, 8e6},
		{func() error { return d.SetSampleRate(4_000_000) }, 4e6},
	} {
		if err := step.do(); err != nil {
			t.Fatal(err)
		}
		if got := d.Bandwidth(); got != step.want {
			t.Errorf("%g Hz, want %g", got, step.want)
		}
	}
	for _, l := range m.log() {
		if l == "bw false 0" {
			t.Error("the module was asked for no width at all")
		}
	}
}
