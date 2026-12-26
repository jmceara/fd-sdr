package native

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// Only this package may import purego: it is built for 64-bit platforms
// alone. A driver importing it directly would make every 32-bit build
// dynamically linked against a libc that may not have what purego needs.
func TestOnlyNativeImportsPurego(t *testing.T) {
	root := ".."
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		if filepath.Base(filepath.Dir(p)) == "native" {
			return nil
		}
		f, perr := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if perr != nil {
			return perr
		}
		for _, im := range f.Imports {
			if strings.Contains(im.Path.Value, "ebitengine/purego") {
				t.Errorf("%s imports purego; go through driver/native", p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
