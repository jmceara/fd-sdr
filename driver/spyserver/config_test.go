package spyserver

import (
	"errors"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

func TestConfigurable(t *testing.T) {
	dev, _ := open(t, newFake(true), Options{clock: noWait{}})
	st, err := dev.Settings()
	if err != nil || len(st) != 1 || st[0].Key != driver.SettingGainIndex {
		t.Fatal(st, err)
	}
	if err := dev.SetSetting(driver.SettingGainIndex, "3"); err != nil {
		t.Fatal(err)
	}
	if st, _ = dev.Settings(); st[0].Value != "3" {
		t.Errorf("%+v", st)
	}
	if err := dev.SetSetting("nothing", "1"); !errors.Is(err, driver.ErrUnavailable) {
		t.Error(err)
	}
}
