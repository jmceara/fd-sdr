//go:build !(linux || darwin || windows)

package main

import "time"

// processCPU is not measured on this platform.
func processCPU() time.Duration { return 0 }
