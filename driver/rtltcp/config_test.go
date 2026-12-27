package rtltcp

import (
	"testing"

	"github.com/jmceara/fd-sdr/driver"
)

func TestConfigurable(t *testing.T) {
	dev, srv := open(t, newDialer(), Options{})
	errc := make(chan error, 1)
	go func() { errc <- dev.SetSetting(driver.SettingRTLAGC, "true") }()
	srv.expect(t, cmd(CmdRTLAGC, 1))
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if st, _ := dev.Settings(); st[0].Value != "true" {
		t.Errorf("%+v", st)
	}
}
