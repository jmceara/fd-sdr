package device

import (
	"os"
	"strings"
)

// usbRoot is the kernel's list of USB devices (a variable for tests).
var usbRoot = "/sys/bus/usb/devices"

// USBProbe returns a token of the USB devices attached (Options.Probe): every
// device directory with its bus device number, which the kernel renews on
// each plug, so unplugging and plugging a dongle into the same port changes it
// too. It reads a few small sysfs files (tens of microseconds). An unreadable
// sysfs gives "", the same every time: discovery then relies on FullEvery and
// Rescan.
func USBProbe() string {
	ents, err := os.ReadDir(usbRoot)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range ents {
		n, err := os.ReadFile(usbRoot + "/" + e.Name() + "/devnum")
		if err != nil {
			continue // an interface, not a device
		}
		b.WriteString(e.Name())
		b.WriteByte('=')
		b.WriteString(strings.TrimSpace(string(n)))
		b.WriteByte(';')
	}
	return b.String()
}
