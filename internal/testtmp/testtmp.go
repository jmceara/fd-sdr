// Package testtmp gives tests a temporary directory that is removed reliably on Windows.
//
// testing.T.TempDir removes its directory in a cleanup that retries on Windows only for "access
// denied" and "sharing violation". A file-system filter driver (antivirus backup or real-time
// scanning) can keep a just-deleted file alive for a few milliseconds after its last handle is
// closed; the directory removal then fails with ERROR_DIR_NOT_EMPTY and the test is reported as
// failed although every assertion passed. Dir removes the directory itself first and retries on
// that one error, on Windows only; any other error is left to the testing package to report.
package testtmp

import (
	"os"
	"testing"
	"time"
)

// retryFor bounds the retries: the filter releases the file within milliseconds.
const retryFor = 5 * time.Second

// Dir returns tb.TempDir() and registers a cleanup that removes it, retrying while Windows reports
// the directory not empty. Cleanups run last-registered first, so the ones the test registers
// after calling Dir (closing a database, stopping a server) run before this removal.
func Dir(tb testing.TB) string {
	tb.Helper()
	dir := tb.TempDir()
	tb.Cleanup(func() { removeAll(dir) })
	return dir
}

// removeAll removes dir, retrying only on the transient "directory not empty" of Windows. Any
// error left is reported by the testing package's own removal, which runs next.
func removeAll(dir string) {
	deadline := time.Now().Add(retryFor)
	for {
		err := os.RemoveAll(dir)
		if err == nil || !dirNotEmpty(err) || time.Now().After(deadline) {
			return
		}
		// Not synchronisation between goroutines: waiting for another process to let go of a file.
		time.Sleep(5 * time.Millisecond)
	}
}
