//go:build amd64 && !purego

package simd

import (
	"slices"
	"testing"

	"golang.org/x/sys/cpu"
)

// TestImpls_CoverThisCPU fails if a vector path this CPU can run is missing
// from Impls (and so silently skipped by every equivalence test), and checks
// that the default is the best one.
func TestImpls_CoverThisCPU(t *testing.T) {
	want := []string{"generic", "sse2"}
	if cpu.X86.HasAVX2 && cpu.X86.HasFMA {
		want = append(want, "avx2")
	}
	if got := Impls(); !slices.Equal(got, want) {
		t.Fatalf("Impls() = %v, want %v", got, want)
	}
	if level != len(want)-1 || Impl() != want[len(want)-1] {
		t.Fatalf("default impl %q (level %d), want %q", Impl(), level, want[len(want)-1])
	}
	if SetImpl("neon") {
		t.Fatal("SetImpl accepted an implementation this CPU lacks")
	}
	t.Logf("CPU: AVX2=%v FMA=%v; testing %v", cpu.X86.HasAVX2, cpu.X86.HasFMA, want)
}
