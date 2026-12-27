package airspyhf

import (
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

func TestConfigurable(t *testing.T) {
	m := newMock(1)
	d, err := openWith(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	m.reset()
	if err := d.SetSetting(driver.SettingAGC, "true"); err != nil || m.log() != "agc true" {
		t.Fatal(m.log(), err)
	}
	if err := d.SetGainElement(false, StageATT, 12); err != nil {
		t.Fatal(err)
	}
	st, _ := d.Settings()
	el, _ := d.GainElements(false)
	if st[0].Value != "false" || el[0].Value != 12 {
		t.Errorf("%+v %+v", st, el)
	}
}
