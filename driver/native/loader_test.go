package native

import (
	"errors"
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"github.com/jmceara/fd-sdr/driver"
)

func TestCandidates_OrderOverrideFileThenDirsThenBare(t *testing.T) {
	files := []string{"liba.so.0", "liba.so"}
	got := candidates(files, "/opt/x/liba.so.0", []string{"/app/native", "/usr/local/lib"})
	want := []Candidate{
		{Path: "/opt/x/liba.so.0"},
		{Path: filepath.Join("/app/native", "liba.so.0")},
		{Path: filepath.Join("/app/native", "liba.so")},
		{Path: filepath.Join("/usr/local/lib", "liba.so.0")},
		{Path: filepath.Join("/usr/local/lib", "liba.so")},
		{Path: "liba.so.0", Bare: true},
		{Path: "liba.so", Bare: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d candidates %v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("candidate %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCandidates_OverrideDirectoryExpandsFileNames(t *testing.T) {
	dir := testtmp.Dir(t)
	got := candidates([]string{"a.dll", "b.dll"}, dir, nil)
	if len(got) != 4 || got[0].Path != filepath.Join(dir, "a.dll") || got[1].Path != filepath.Join(dir, "b.dll") {
		t.Fatalf("override dir not expanded first: %+v", got)
	}
	if !got[2].Bare || !got[3].Bare {
		t.Fatalf("bare names must come last: %+v", got)
	}
}

func TestCandidates_NoDuplicates(t *testing.T) {
	got := candidates([]string{"x"}, "", []string{"/d", "/d"})
	if len(got) != 2 {
		t.Fatalf("duplicates kept: %+v", got)
	}
}

func TestNamesForOS(t *testing.T) {
	n := Names{Linux: []string{"l"}, Windows: []string{"w"}, Darwin: []string{"d"}}
	if n.ForOS("windows")[0] != "w" || n.ForOS("darwin")[0] != "d" || n.ForOS("linux")[0] != "l" || n.ForOS("freebsd")[0] != "l" {
		t.Fatal("ForOS mapping wrong")
	}
}

func TestOpen_MissingLibraryIsUnavailableWithReason(t *testing.T) {
	dir := testtmp.Dir(t)
	spec := Spec{
		Name:  "libnothere",
		Files: Names{Linux: []string{"libnothere-fd.so.9"}, Windows: []string{"nothere-fd.dll"}, Darwin: []string{"libnothere-fd.dylib"}},
		Hint:  "install it",
	}
	lib, err := Open(spec, dir)
	if lib != nil || err == nil {
		t.Fatalf("Open of a missing library succeeded: %v", lib)
	}
	if !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("error %v does not match ErrUnavailable", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "libnothere") {
		t.Errorf("reason lacks the library name: %s", msg)
	}
	if Supported() {
		if !strings.Contains(msg, dir) || !strings.Contains(msg, "install it") || !strings.Contains(msg, "(absent)") {
			t.Errorf("reason must list the tried override path and the hint: %s", msg)
		}
	}
}

func TestOpen_OverrideFileThatIsNotALibrary(t *testing.T) {
	if !Supported() {
		t.Skip("platform loads no native libraries")
	}
	f := filepath.Join(testtmp.Dir(t), "fake-lib.bin")
	if err := os.WriteFile(f, []byte("not a library"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(Spec{Name: "fake", Files: Names{Linux: []string{"libnothere-fd.so.9"}, Windows: []string{"nothere-fd.dll"}, Darwin: []string{"libnothere-fd.dylib"}}}, f)
	if !errors.Is(err, driver.ErrUnavailable) || !strings.Contains(err.Error(), f) {
		t.Fatalf("want Unavailable naming %s, got %v", f, err)
	}
}

// systemLib is a library every supported machine has, for Bind tests.
func systemLib() Spec {
	return Spec{Name: "system C library", Files: Names{
		Linux:   []string{"libc.so.6"},
		Windows: []string{"kernel32.dll"},
		Darwin:  []string{"/usr/lib/libSystem.B.dylib"},
	}}
}

func TestBind_MissingSymbolIsUnavailableAndOptionalIsZero(t *testing.T) {
	if !Supported() {
		t.Skip("platform loads no native libraries")
	}
	lib, err := Open(systemLib(), "")
	if err != nil {
		t.Fatalf("open system library: %v", err)
	}
	t.Cleanup(func() { _ = lib.Close() })

	present := "strlen"
	if runtime.GOOS == "windows" {
		present = "GetTickCount64"
	}
	var a, b, c uintptr
	b = 99
	err = lib.Bind([]Sym{{Name: present, Fn: &a}, {Name: "fd_no_such_symbol_opt", Fn: &b, Optional: true}})
	if err != nil || a == 0 || b != 0 {
		t.Fatalf("Bind: err=%v a=%x b=%x", err, a, b)
	}
	err = lib.Bind([]Sym{{Name: "fd_no_such_symbol", Fn: &c}})
	if !errors.Is(err, driver.ErrUnavailable) || !strings.Contains(err.Error(), "fd_no_such_symbol") {
		t.Fatalf("missing required symbol: %v", err)
	}
}

func TestClose_Idempotent(t *testing.T) {
	if !Supported() {
		t.Skip("platform loads no native libraries")
	}
	lib, err := Open(systemLib(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Close(); err != nil {
		t.Fatal(err)
	}
	if err := lib.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	var p uintptr
	if err := lib.Bind([]Sym{{Name: "x", Fn: &p}}); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("Bind after Close: %v", err)
	}
}

func TestCStringHelpers(t *testing.T) {
	b := CString("abc")
	if len(b) != 4 || b[3] != 0 {
		t.Fatalf("CString = %v", b)
	}
	if CStr([]byte{'h', 'i', 0, 'x'}) != "hi" || CStr([]byte("full")) != "full" {
		t.Fatal("CStr wrong")
	}
	buf := []byte{'o', 'k', 0, 'z'}
	if s := GoString(addr(buf), 4); s != "ok" {
		t.Fatalf("GoString = %q", s)
	}
	if GoString(0, 10) != "" {
		t.Fatal("GoString(0) must be empty")
	}
	full := []byte("abcd")
	if s := GoString(addr(full), 2); s != "ab" {
		t.Fatalf("GoString bounded = %q", s)
	}
	runtime.KeepAlive(buf)
	runtime.KeepAlive(full)
}

func addr(b []byte) uintptr { return uintptr(unsafe.Pointer(&b[0])) }
