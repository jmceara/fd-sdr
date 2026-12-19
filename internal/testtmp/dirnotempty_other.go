//go:build !windows

package testtmp

// dirNotEmpty is false off Windows: there a directory that is not empty after RemoveAll means
// something in the test is still writing to it, a bug to fix rather than to retry.
func dirNotEmpty(error) bool { return false }
