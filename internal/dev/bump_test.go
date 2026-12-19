package main

import (
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"os"
	"path/filepath"
	"testing"
)

func fakeRoot(t *testing.T, build string) string {
	t.Helper()
	root := testtmp.Dir(t)
	if err := os.Mkdir(filepath.Join(root, "version"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"VERSION": "0.1.0\n", "build.num": build} {
		if err := os.WriteFile(filepath.Join(root, "version", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestBumpAdvancesAndPersists(t *testing.T) {
	root := fakeRoot(t, "41\n")
	for _, want := range []string{"0.1.0.42", "0.1.0.43"} {
		got, err := bump(root)
		if err != nil || got != want {
			t.Fatalf("bump = %q, %v; want %q", got, err, want)
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "version", "build.num"))
	if err != nil || string(raw) != "43\n" {
		t.Fatalf("build.num = %q, %v", raw, err)
	}
}

func TestBumpRefusesMergeConflict(t *testing.T) {
	if _, err := bump(fakeRoot(t, "<<<<<<< HEAD\n4\n=======\n5\n>>>>>>> x\n")); err == nil {
		t.Fatal("a conflicted build.num must be an error")
	}
}
