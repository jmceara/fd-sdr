//go:build windows

package testtmp

import (
	"errors"
	"syscall"
)

// errorDirNotEmpty is ERROR_DIR_NOT_EMPTY (winerror.h).
const errorDirNotEmpty = syscall.Errno(145)

func dirNotEmpty(err error) bool { return errors.Is(err, errorDirNotEmpty) }
