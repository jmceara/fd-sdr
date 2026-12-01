package driver

import "errors"

var (
	// ErrUnavailable means the driver cannot work on this machine (library
	// missing, platform unsupported). It is never a crash: callers show the reason.
	ErrUnavailable = errors.New("sdr: driver unavailable")
	// ErrBusy means the device exists but another process or claim owns it.
	ErrBusy = errors.New("sdr: device busy")
	// ErrLost means the device disappeared or the stream broke while running.
	ErrLost = errors.New("sdr: device lost")
	// ErrNotFound means no device matches the requested serial or index.
	ErrNotFound = errors.New("sdr: device not found")
)

// unavailableError carries the human reason while matching ErrUnavailable.
type unavailableError struct{ reason string }

func (e *unavailableError) Error() string { return "sdr: driver unavailable: " + e.reason }

func (e *unavailableError) Is(target error) bool { return target == ErrUnavailable }

// Unavailable returns an error that matches errors.Is(err, ErrUnavailable)
// and carries the reason (for example "librtlsdr.so.0 not found").
func Unavailable(reason string) error { return &unavailableError{reason: reason} }
