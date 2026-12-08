// Package native loads vendor SDR libraries (librtlsdr, libairspy, SoapySDR)
// at run time without cgo. It finds the library file in a fixed
// order, resolves the symbols a driver needs and reports every failure as a
// driver.ErrUnavailable-matching error with a reason a user can act on.
//
// Search order:
//  1. the override from the configuration: a file, or a directory holding one
//     of the library's file names;
//  2. the app-local directories (Windows: %LOCALAPPDATA%\FD\native,
//     then <exe dir>\native; Linux/macOS: <exe dir>/native, then the usual
//     /usr/local and Homebrew prefixes that the dynamic linker cache may miss);
//  3. the bare system names, resolved by the platform loader (ld.so cache,
//     PATH on Windows).
//
// Only 64-bit linux, windows/amd64 and darwin load anything;
// elsewhere Open reports the platform as unsupported.
package native

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/jmceara/fd-sdr/driver"
)

// Names lists the file names of one library per operating system, most
// specific (versioned) first.
type Names struct {
	Linux   []string
	Windows []string
	Darwin  []string
}

// ForOS returns the names for goos.
func (n Names) ForOS(goos string) []string {
	switch goos {
	case "windows":
		return n.Windows
	case "darwin":
		return n.Darwin
	}
	return n.Linux
}

// Spec describes a library to load.
type Spec struct {
	// Name is the short human name used in messages ("librtlsdr").
	Name string
	// Files are the candidate file names per OS.
	Files Names
	// Preload are libraries the library uses without declaring them (Linux and macOS): each is loaded first with
	// its symbols visible to later loads. A failure is ignored; the library then reports what it misses.
	Preload Names
	// Hint is appended to the "not found" reason (what to install, where).
	Hint string
}

// Library is a loaded native library.
type Library struct {
	Name string // Spec.Name
	Path string // what was loaded: an absolute path or a bare system name

	mu     sync.Mutex
	handle uintptr
}

// Sym is one symbol to resolve with Bind.
type Sym struct {
	Name     string
	Fn       *uintptr
	Optional bool // a missing optional symbol leaves *Fn at 0
}

// Supported reports whether this platform can load native libraries at all.
func Supported() bool { return platformSupported }

// Candidate is one place Open tries, in order.
type Candidate struct {
	Path string
	Bare bool // a bare name for the platform loader (no existence check)
}

// Candidates returns the ordered list of places Open tries for spec on this
// machine. override may be empty, a file or a directory.
func Candidates(spec Spec, override string) []Candidate {
	return candidates(spec.Files.ForOS(runtime.GOOS), override, appDirs())
}

func candidates(files []string, override string, dirs []string) []Candidate {
	var out []Candidate
	seen := map[string]bool{}
	add := func(c Candidate) {
		if c.Path == "" || seen[c.Path] {
			return
		}
		seen[c.Path] = true
		out = append(out, c)
	}
	if override != "" {
		if st, err := os.Stat(override); err == nil && st.IsDir() {
			for _, f := range files {
				add(Candidate{Path: filepath.Join(override, f)})
			}
		} else {
			add(Candidate{Path: override})
		}
	}
	for _, d := range dirs {
		for _, f := range files {
			add(Candidate{Path: filepath.Join(d, f)})
		}
	}
	for _, f := range files {
		add(Candidate{Path: f, Bare: true})
	}
	return out
}

// Open loads the library described by spec. override is the configured path
// (file or directory) or empty. The error matches driver.ErrUnavailable and
// lists every place tried.
func Open(spec Spec, override string) (*Library, error) {
	if !platformSupported {
		return nil, driver.Unavailable(fmt.Sprintf("%s: native SDR libraries are not supported on %s/%s (64-bit only)",
			spec.Name, runtime.GOOS, runtime.GOARCH))
	}
	cands := Candidates(spec, override)
	if len(cands) == 0 {
		return nil, driver.Unavailable(spec.Name + ": no file names known for " + runtime.GOOS)
	}
	for _, f := range spec.Preload.ForOS(runtime.GOOS) {
		preload(f)
	}
	var tried []string
	for _, c := range cands {
		if !c.Bare {
			if _, err := os.Stat(c.Path); err != nil {
				tried = append(tried, c.Path+" (absent)")
				continue
			}
		}
		h, err := openLib(c.Path, c.Bare)
		if err != nil {
			tried = append(tried, c.Path+" ("+shortErr(err)+")")
			continue
		}
		return &Library{Name: spec.Name, Path: c.Path, handle: h}, nil
	}
	reason := spec.Name + " not found; tried " + strings.Join(tried, ", ")
	if spec.Hint != "" {
		reason += ". " + spec.Hint
	}
	return nil, driver.Unavailable(reason)
}

// Bind resolves every symbol. A missing required symbol closes nothing but
// returns an ErrUnavailable-matching error naming it (usually a library that
// is too old or not the expected variant).
func (l *Library) Bind(syms []Sym) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.handle == 0 {
		return driver.Unavailable(l.Name + ": library closed")
	}
	var missing []string
	for _, s := range syms {
		p, err := lookupSym(l.handle, s.Name)
		if err != nil || p == 0 {
			*s.Fn = 0
			if !s.Optional {
				missing = append(missing, s.Name)
			}
			continue
		}
		*s.Fn = p
	}
	if len(missing) > 0 {
		return driver.Unavailable(fmt.Sprintf("%s at %s lacks %s (too old or a different variant)",
			l.Name, l.Path, strings.Join(missing, ", ")))
	}
	return nil
}

// Close unloads the library. Drivers normally keep a library loaded for the
// life of the process (a library may own threads); Close exists for tests.
func (l *Library) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.handle == 0 {
		return nil
	}
	err := closeLib(l.handle)
	l.handle = 0
	return err
}

// shortErr keeps loader messages on one line.
func shortErr(err error) string {
	s := strings.TrimSpace(err.Error())
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return "load failed"
	}
	return s
}

// exeDir returns the directory of the running executable, or "".
func exeDir() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Dir(p)
}

// GoString copies the NUL-terminated C string at p (at most max bytes).
// p == 0 gives "".
func GoString(p uintptr, max int) string {
	if p == 0 {
		return ""
	}
	b := unsafe.Slice((*byte)(ptr(p)), max)
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

// CStr returns the NUL-terminated prefix of buf as a Go string.
func CStr(buf []byte) string {
	for i, c := range buf {
		if c == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

// CString returns s as a NUL-terminated byte slice (keep it alive across the call).
func CString(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

// escapeHatch receives every Out pointer so the compiler must treat it as
// escaped: heap-allocated and possibly modified by any opaque call.
var escapeHatch atomic.Pointer[byte]

// Out marks p as a C out-parameter: it forces p to the heap and makes the
// compiler reload *p after a Call. Without it a local whose address travels
// only as a uintptr may stay on the stack and be read back stale (seen on
// linux/arm64). Use it for every buffer C writes into:
//
//	n := native.Out(new(uint32))
//	native.Call(fn, uintptr(unsafe.Pointer(n)))
func Out[T any](p *T) *T {
	escapeHatch.Store((*byte)(unsafe.Pointer(p)))
	return p
}

// ptr converts a C address to unsafe.Pointer without tripping go vet's
// uintptr-to-Pointer check (the memory is C memory, invisible to the GC).
func ptr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

// Ptr is ptr for driver packages.
func Ptr(p uintptr) unsafe.Pointer { return ptr(p) }
