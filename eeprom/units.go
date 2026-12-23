package eeprom

import (
	"slices"

	"github.com/jmceara/fd-sdr/device"
)

// UnitsOf turns the entries of a device manager into the units a Service works on: the RTL-SDR ones that are plugged
// in. ours names the lease owners that are modules of the calling application (the ones its Release can stop); any other
// owner, and every external claim, is a holder the application cannot release. A unit sharing its serial with another
// is marked Duplicate and is never ours: which of the two the lease belongs to cannot be told by serial.
func UnitsOf(entries []device.Entry, ours ...string) []Unit {
	var out []Unit
	for _, e := range entries {
		if e.Info.Driver != "rtlsdr" || e.State == device.Lost { // an unplugged one has no index and holds no serial
			continue
		}
		u := Unit{Index: e.Index, Serial: e.Info.Serial, Name: e.Info.Name, Owner: e.Owner, External: e.External, Duplicate: e.Duplicate}
		if e.State == device.Busy && u.Owner == "" {
			u.Owner = "another program"
		}
		u.Ours = !e.External && !e.Duplicate && slices.Contains(ours, e.Owner)
		out = append(out, u)
	}
	return out
}
