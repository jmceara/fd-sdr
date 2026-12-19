package testtmp

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestDir_IsRemovedByItsCleanup(t *testing.T) {
	var dir string
	t.Run("inner", func(t *testing.T) {
		dir = Dir(t)
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory still there after the cleanup: %v", err)
	}
}

func TestRemoveAll_MissingDirectoryIsNotAnError(t *testing.T) {
	removeAll(filepath.Join(t.TempDir(), "missing")) // returns at once
}

// rawTempDir matches a direct call of the testing package's TempDir.
var rawTempDir = regexp.MustCompile(`\b(t|tb|f|b)\.TempDir\(\)`)

// Every test of this module takes its temporary directory from Dir: a direct TempDir call brings
// back the spurious cleanup failure on Windows.
func TestNoDirectTempDirCalls(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	self, _ := filepath.Abs(".")
	var bad []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata" || d.Name() == "vendor") {
				return filepath.SkipDir
			}
			if path != root {
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir // another module
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || filepath.Dir(path) == self {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if rawTempDir.Match(b) {
			rel, _ := filepath.Rel(root, path)
			bad = append(bad, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range bad {
		t.Errorf("%s calls TempDir directly: use testtmp.Dir(t)", f)
	}
}
