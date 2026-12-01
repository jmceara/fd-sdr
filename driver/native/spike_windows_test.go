//go:build windows && amd64

package native

import (
	"fmt"
	"testing"
	"unsafe"
)

type winSpike struct {
	createThread, wait, closeHandle, qpc, qsort uintptr
	counter                                     int64
}

var ws *winSpike

func winLibs(t *testing.T) *winSpike {
	t.Helper()
	if ws != nil {
		return ws
	}
	k32, err := Open(Spec{Name: "kernel32", Files: Names{Windows: []string{"kernel32.dll"}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	crt, err := Open(Spec{Name: "msvcrt", Files: Names{Windows: []string{"msvcrt.dll"}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	s := new(winSpike)
	if err := k32.Bind([]Sym{
		{Name: "CreateThread", Fn: &s.createThread},
		{Name: "WaitForSingleObject", Fn: &s.wait},
		{Name: "CloseHandle", Fn: &s.closeHandle},
		{Name: "QueryPerformanceCounter", Fn: &s.qpc},
	}); err != nil {
		t.Fatal(err)
	}
	if err := crt.Bind([]Sym{{Name: "qsort", Fn: &s.qsort}}); err != nil {
		t.Fatal(err)
	}
	ws = s
	return s
}

// runForeignThread starts a Win32 thread (not created by the Go runtime) whose
// start routine is cb, and waits for it.
func runForeignThread(t *testing.T, cb, arg uintptr, _ int) error {
	s := winLibs(t)
	h := Call(s.createThread, 0, 0, cb, arg, 0, 0)
	if h == 0 {
		return fmt.Errorf("CreateThread failed")
	}
	if r := Call(s.wait, h, 0xFFFFFFFF); r != 0 {
		return fmt.Errorf("WaitForSingleObject = %d", r)
	}
	Call(s.closeHandle, h)
	return nil
}

func qsortFn(t *testing.T) uintptr { return winLibs(t).qsort }

func clockCall(t *testing.T) func() {
	s := winLibs(t)
	args := []uintptr{uintptr(unsafe.Pointer(&s.counter))}
	return func() { CallArgs(s.qpc, args) }
}
