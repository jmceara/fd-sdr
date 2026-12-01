// Package version is the version of this module, MAJOR.MINOR.PATCH.BUILD.
//
// VERSION holds MAJOR.MINOR.PATCH and is edited by hand. build.num holds BUILD
// and is advanced by every development build and test run made through
// internal/dev. Both are committed, so the numbering is one sequence shared by
// every machine, and both are embedded, so any build reports them without
// linker flags.
package version

import (
	_ "embed"
	"strings"
)

var (
	//go:embed VERSION
	base string
	//go:embed build.num
	build string
)

// String returns the full version, for example "0.1.0.12".
func String() string {
	return strings.TrimSpace(base) + "." + strings.TrimSpace(build)
}
