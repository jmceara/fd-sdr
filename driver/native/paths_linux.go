//go:build linux && (amd64 || arm64)

package native

import "path/filepath"

// appDirs: the app-local native/ directory, then the prefix the RTL-SDR Blog
// and Airspy CMake installs use (/usr/local/lib is often missing from the
// ld.so cache until ldconfig runs, so bare-name dlopen would miss it).
func appDirs() []string {
	var dirs []string
	if d := exeDir(); d != "" {
		dirs = append(dirs, filepath.Join(d, "native"))
	}
	return append(dirs, "/usr/local/lib", "/usr/local/lib64")
}
