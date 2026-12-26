//go:build (linux && (amd64 || arm64)) || (darwin && (amd64 || arm64))

package native

import "github.com/ebitengine/purego"

const platformSupported = true

func openLib(path string, _ bool) (uintptr, error) {
	return purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
}

func preload(name string) { _, _ = purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_GLOBAL) }

func lookupSym(h uintptr, name string) (uintptr, error) { return purego.Dlsym(h, name) }

func closeLib(h uintptr) error { return purego.Dlclose(h) }

// Call calls the C function fn with integer/pointer arguments and returns its
// integer result, for control paths: on Linux/macOS it allocates the argument
// slice (purego.SyscallN is //go:uintptrescapes). Hot loops use CallArgs.
//
// Pointers passed as uintptr must point to heap memory the caller keeps alive
// across the call (pool buffers, fields of heap structs). Never pass the
// address of a local: it does not escape, and the compiler may keep a stale
// copy of an out-parameter in a register (seen on linux/arm64).
func Call(fn uintptr, args ...uintptr) uintptr {
	r, _, _ := purego.SyscallN(fn, args...)
	return r
}

// CallArgs is Call with a caller-owned, preallocated argument slice: zero
// allocations per call (measured on linux/amd64 and linux/arm64).
// Fill args before each call; do not share one slice between goroutines.
func CallArgs(fn uintptr, args []uintptr) uintptr {
	r, _, _ := purego.SyscallN(fn, args...)
	return r
}

// NewCallback turns a Go func into a C function pointer. Callbacks are never
// freed and a process may create at most ~2000: create one per driver, not
// one per device or stream.
func NewCallback(fn any) uintptr { return purego.NewCallback(fn) }

// RegisterFunc binds the C function at fn to the Go function variable *fptr
// (a pointer to a func), for signatures SyscallN cannot place, such as mixed
// integer and float arguments.
func RegisterFunc(fptr any, fn uintptr) { purego.RegisterFunc(fptr, fn) }
