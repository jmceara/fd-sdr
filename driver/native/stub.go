//go:build !((linux && (amd64 || arm64)) || (darwin && (amd64 || arm64)) || (windows && amd64))

package native

import "errors"

// Native SDR libraries are 64-bit only: every other platform
// compiles, but Open reports Unavailable and nothing is ever called.
const platformSupported = false

var errUnsupported = errors.New("unsupported platform")

func appDirs() []string { return nil }

func openLib(string, bool) (uintptr, error) { return 0, errUnsupported }

func preload(string) {}

func lookupSym(uintptr, string) (uintptr, error) { return 0, errUnsupported }

func closeLib(uintptr) error { return nil }

// Call is never reached on an unsupported platform (no library loads).
func Call(uintptr, ...uintptr) uintptr { return 0 }

// CallArgs is never reached on an unsupported platform.
func CallArgs(uintptr, []uintptr) uintptr { return 0 }

// NewCallback returns 0 on an unsupported platform.
func NewCallback(any) uintptr { return 0 }

// RegisterFunc does nothing on an unsupported platform: no library loads, so
// the bound function is never called.
func RegisterFunc(any, uintptr) {}
