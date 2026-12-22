package adsb

import (
	"errors"
	"io/fs"

	"github.com/jmceara/fd-sdr/driver/iqfile"
)

// OpenRecording opens a file of samples as a device. Its JSON sidecar says
// what is in it; without one, the extension does (.cu8, .cs16, .cf32; anything
// else, such as .bin or .iq, is taken as unsigned 8-bit) and rate is the
// sample rate (0 = Rate24). realtime replays at the speed of the recording,
// loop starts again at the end.
func OpenRecording(path string, rate int, realtime, loop bool) (*iqfile.Device, error) {
	side, err := iqfile.ReadSidecar(iqfile.SidecarPath(path))
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		side = iqfile.Sidecar{Rate: Rate24, Format: "cu8", CenterHz: FrequencyHz}
		if f, err := iqfile.FormatOf(path); err == nil {
			side.Format = f.String()
		}
	default:
		return nil, err
	}
	if rate != 0 {
		side.Rate = rate
	}
	return iqfile.Open(iqfile.Options{Path: path, Realtime: realtime, Loop: loop, Sidecar: &side})
}
