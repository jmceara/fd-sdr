package device

import (
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"os"
	"path/filepath"
	"testing"
)

// Unplugging a dongle and plugging it into the same port keeps the sysfs name
// but renews devnum: the token must change.
func TestUSBProbe_SeesReplugOnTheSamePort(t *testing.T) {
	root := testtmp.Dir(t)
	old := usbRoot
	usbRoot = root
	t.Cleanup(func() { usbRoot = old })
	mk := func(name, devnum string) {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if devnum != "" {
			if err := os.WriteFile(filepath.Join(dir, "devnum"), []byte(devnum+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("usb1", "1")
	mk("1-1.4", "5")
	mk("1-1.4:1.0", "") // an interface: no devnum
	a := USBProbe()
	if a != "1-1.4=5;usb1=1;" {
		t.Fatalf("token %q", a)
	}
	if USBProbe() != a {
		t.Fatal("same hardware, different token")
	}
	mk("1-1.4", "6")
	if USBProbe() == a {
		t.Fatal("replug not seen")
	}
}
