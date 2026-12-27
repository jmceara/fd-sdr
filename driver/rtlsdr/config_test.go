package rtlsdr

import (
	"errors"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

func TestConfigurable(t *testing.T) {
	m := newMock("a")
	d, err := openWith(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	m.reset()
	for _, s := range [][2]string{{driver.SettingRTLAGC, "true"}, {driver.SettingDirectSampling, "2"}, {driver.SettingDirectSampling, "0"}} {
		if err := d.SetSetting(s[0], s[1]); err != nil {
			t.Fatal(s, err)
		}
	}
	if err := d.SetBandwidth(false, 1_500_000); err != nil {
		t.Fatal(err)
	}
	hasSeq(t, m.log(), "agc true", "bandwidth 1500000")
	st, err := d.Settings()
	if err != nil || st[0].Value != "true" || st[1].Value != "0" {
		t.Fatal(st, err)
	}
	if err := d.SetSetting("nothing", "1"); !errors.Is(err, driver.ErrUnavailable) {
		t.Error(err)
	}
	if err := d.SetBandwidth(false, 1); err == nil {
		t.Error("a bandwidth of 1 Hz was accepted")
	}
}
