//go:build !linux

package device

// USBProbe is nil where no cheap probe exists: every periodic pass lists the
// sources (Options.Probe).
var USBProbe func() string
