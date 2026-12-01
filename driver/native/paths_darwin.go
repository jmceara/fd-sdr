//go:build darwin && (amd64 || arm64)

package native

import "path/filepath"

// appDirs: the app-local native/ directory, then the Homebrew prefixes
// (Apple Silicon, Intel) and MacPorts.
func appDirs() []string {
	var dirs []string
	if d := exeDir(); d != "" {
		dirs = append(dirs, filepath.Join(d, "native"))
	}
	return append(dirs, "/opt/homebrew/lib", "/usr/local/lib", "/opt/local/lib")
}
