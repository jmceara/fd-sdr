//go:build linux || darwin

package cputime

import (
	"syscall"
	"time"
)

// Process returns user+system CPU time of this process.
func Process() time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
