//go:build (linux && (amd64 || arm64)) || (darwin && (amd64 || arm64))

package native

import (
	"fmt"
	"testing"
	"unsafe"
)

type unixSpike struct {
	create, join, clock, qsort uintptr
	ts                         [2]int64
}

var us *unixSpike

func unixLibs(t *testing.T) *unixSpike {
	t.Helper()
	if us != nil {
		return us
	}
	libc, err := Open(Spec{Name: "libc", Files: Names{
		Linux:  []string{"libc.so.6"},
		Darwin: []string{"/usr/lib/libSystem.B.dylib"},
	}}, "")
	if err != nil {
		t.Fatal(err)
	}
	s := new(unixSpike)
	if err := libc.Bind([]Sym{
		{Name: "pthread_create", Fn: &s.create, Optional: true},
		{Name: "pthread_join", Fn: &s.join, Optional: true},
		{Name: "clock_gettime", Fn: &s.clock},
		{Name: "qsort", Fn: &s.qsort},
	}); err != nil {
		t.Fatal(err)
	}
	if s.create == 0 { // glibc < 2.34 keeps pthread in its own library
		pt, err := Open(Spec{Name: "libpthread", Files: Names{Linux: []string{"libpthread.so.0"}}}, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := pt.Bind([]Sym{{Name: "pthread_create", Fn: &s.create}, {Name: "pthread_join", Fn: &s.join}}); err != nil {
			t.Fatal(err)
		}
	}
	us = s
	return s
}

// runForeignThread starts a pthread (not created by the Go runtime) whose
// start routine is cb, and joins it. The tid out-parameter goes through Out:
// a plain new(uint64) whose address only travels as a uintptr stayed on the
// stack and was read back as 0 on linux/arm64 (pthread_join → ESRCH).
func runForeignThread(t *testing.T, cb, arg uintptr, _ int) error {
	s := unixLibs(t)
	tid := Out(new(uint64))
	if r := Call(s.create, uintptr(unsafe.Pointer(tid)), 0, cb, arg); int32(r) != 0 {
		return fmt.Errorf("pthread_create = %d", int32(r))
	}
	if r := Call(s.join, uintptr(*tid), 0); int32(r) != 0 {
		return fmt.Errorf("pthread_join = %d", int32(r))
	}
	return nil
}

func qsortFn(t *testing.T) uintptr { return unixLibs(t).qsort }

func clockCall(t *testing.T) func() {
	s := unixLibs(t)
	args := []uintptr{1, uintptr(unsafe.Pointer(&s.ts))} // CLOCK_MONOTONIC
	return func() { CallArgs(s.clock, args) }
}
