//go:build windows && amd64

package native

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/windows"
)

const platformSupported = true

// appDirs: the installer target %LOCALAPPDATA%\FD\native, then
// <exe dir>\native. Bare names afterwards go through the normal DLL search
// (exe dir, system dirs, PATH).
func appDirs() []string {
	var dirs []string
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		dirs = append(dirs, filepath.Join(la, "FD", "native"))
	}
	if d := exeDir(); d != "" {
		dirs = append(dirs, filepath.Join(d, "native"))
	}
	return dirs
}

// openLib loads a DLL. An absolute path is loaded so that its own directory
// is searched for its dependencies (pthreadVC2.dll, libusb-1.0.dll,
// msvcr100.dll ship next to rtlsdr.dll/airspy.dll).
func openLib(path string, bare bool) (uintptr, error) {
	if bare {
		h, err := windows.LoadLibraryEx(path, 0, 0)
		return uintptr(h), err
	}
	h, err := windows.LoadLibraryEx(path, 0,
		windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)
	return uintptr(h), err
}

func preload(string) {} // a DLL always names what it needs

func lookupSym(h uintptr, name string) (uintptr, error) {
	return windows.GetProcAddress(windows.Handle(h), name)
}

func closeLib(h uintptr) error { return windows.FreeLibrary(windows.Handle(h)) }

// Call calls the C function fn with integer/pointer arguments and returns its
// integer result. It uses syscall.SyscallN directly: purego.SyscallN is
// //go:uintptrescapes and allocates the argument slice on every call
// (measured); syscall.SyscallN does not.
//
// Pointers passed as uintptr must point to heap memory the caller keeps alive
// across the call (pool buffers, fields of heap structs). Never pass the
// address of a local: it does not escape, and the compiler may keep a stale
// copy of an out-parameter in a register (seen on linux/arm64).
func Call(fn uintptr, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(fn, args...)
	return r
}

// CallArgs is Call with a caller-owned, preallocated argument slice (the
// portable zero-allocation form; Linux/macOS need it).
func CallArgs(fn uintptr, args []uintptr) uintptr {
	r, _, _ := syscall.SyscallN(fn, args...)
	return r
}

// NewCallback turns a Go func into a C function pointer (cdecl when its first
// parameter is purego.CDecl; on amd64 there is one convention). Callbacks are
// never freed and a process may create at most ~2000: create one per driver.
func NewCallback(fn any) uintptr { return purego.NewCallback(fn) }

// RegisterFunc binds the C function at fn to the Go function variable *fptr
// (a pointer to a func), for signatures SyscallN cannot place, such as mixed
// integer and float arguments.
func RegisterFunc(fptr any, fn uintptr) { purego.RegisterFunc(fptr, fn) }
