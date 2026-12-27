package airspy

import (
	"strings"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

func TestConfigurable(t *testing.T) {
	m := newMock(miniFW, 1)
	d, err := openWith(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	m.reset()
	if err := d.SetGainElement(false, StageLNA, 9); err != nil {
		t.Fatal(err)
	}
	if err := d.SetSetting(driver.SettingLNAAGC, "true"); err != nil {
		t.Fatal(err)
	}
	st, err := d.Settings()
	if err != nil || st[0].Value != "true" || st[1].Value != "false" {
		t.Fatal(st, err)
	}
	m.reset()
	if err := d.SetSetting(driver.SettingLNAAGC, "false"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.log(), ","); got != "lnaagc false,lna 9" {
		t.Errorf("calls %s", got)
	}
	el, _ := d.GainElements(false)
	if len(el) != 3 || el[0].Value != 9 || el[0].Max != 14 {
		t.Errorf("%+v", el)
	}
}
