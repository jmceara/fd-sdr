// Package repoguard keeps this repository self-contained: nothing in it may
// point at a private parent project, internal planning documents, the author's
// test machines or assistant instruction files.
package repoguard

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The patterns are assembled from pieces so that this file does not match itself.
var forbidden = map[string]*regexp.Regexp{
	"parent project":     regexp.MustCompile(`(?i)flight` + `data|fee` + `der`),
	"decision record":    regexp.MustCompile(`\bAD` + `R-[0-9]`),
	"task number":        regexp.MustCompile(`\bT-0[0-9]{2}\b`),
	"private documents":  regexp.MustCompile(`docs/(sp` + `ec|know` + `ledge|ru` + `les|deci` + `sions)/`),
	"test machine names": regexp.MustCompile(`(?i)sat-rec` + `eiver|skyrec` + `eiver`),
	"assistant files":    regexp.MustCompile(`CLA` + `UDE\.md|AG` + `ENTS\.md|GEM` + `INI\.md|\.cur` + `sorrules|\.cline` + `rules`),
}

func TestRepositoryIsSelfContained(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "bin", "third_party", "repoguard", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".woff2", ".png", ".jpg", ".exe", ".dll", ".num", ".db":
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			for what, re := range forbidden {
				if m := re.FindString(line); m != "" {
					t.Errorf("%s:%d mentions the %s (%q)", path, i+1, what, m)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
