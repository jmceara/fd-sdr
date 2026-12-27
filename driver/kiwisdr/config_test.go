package kiwisdr

import (
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

func TestConfigurable(t *testing.T) {
	d := newDialer(t)
	dev, _ := openDev(t, options(d), d)
	if err := dev.SetGainElement(false, stageGain, 40); err != nil {
		t.Fatal(err)
	}
	st, _ := dev.Settings()
	el, _ := dev.GainElements(false)
	if st[0].Value != "false" || el[0].Value != 40 {
		t.Errorf("%+v %+v", st, el)
	}
	if err := dev.SetSetting(driver.SettingAGC, "true"); err != nil {
		t.Fatal(err)
	}
}
