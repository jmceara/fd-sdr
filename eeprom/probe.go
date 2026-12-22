package eeprom

import (
	"context"
	"errors"
	"fmt"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/rtlsdr"
)

// OpenProbe tries to open the RTL-SDR at librtlsdr index with this library's own driver and closes it at once. A
// unit another program holds answers driver.ErrBusy: the one reliable proof that rtl_eeprom could not get it
// either (a program the process scan does not know holds it just the same).
func OpenProbe(_ context.Context, index int) error {
	d, err := rtlsdr.Open(rtlsdr.Options{Index: index})
	if err != nil {
		if errors.Is(err, driver.ErrBusy) {
			return fmt.Errorf("%w: %v", ErrBusy, err)
		}
		return err
	}
	return d.Close()
}
