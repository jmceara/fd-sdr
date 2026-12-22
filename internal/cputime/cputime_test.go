package cputime

import "testing"

func TestProcess_Monotonic(t *testing.T) {
	a := Process()
	x := 0
	for i := range 1_000_000 {
		x += i
	}
	_ = x
	if Process() < a {
		t.Fatal("CPU time went backwards")
	}
}
