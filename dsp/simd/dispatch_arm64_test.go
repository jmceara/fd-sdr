//go:build arm64 && !purego

package simd

import (
	"slices"
	"testing"
)

// TestImpls_CoverThisCPU fails if NEON is missing from Impls (and so silently
// skipped by every equivalence test), and checks that it is the default.
func TestImpls_CoverThisCPU(t *testing.T) {
	want := []string{"generic", "neon"}
	if got := Impls(); !slices.Equal(got, want) {
		t.Fatalf("Impls() = %v, want %v", got, want)
	}
	if level != levelNEON || Impl() != "neon" {
		t.Fatalf("default impl %q (level %d), want neon", Impl(), level)
	}
	if SetImpl("avx2") {
		t.Fatal("SetImpl accepted an implementation this CPU lacks")
	}
}
