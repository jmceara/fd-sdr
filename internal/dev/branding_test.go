package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// brandingInUse maps every picture the program uses to its source in branding/ ("Current use" in
// branding/README.md).
var brandingInUse = map[string]string{
	"cmd/sdrprobe/winres/icon.ico":  "app/app.ico",
	"cmd/iqrec/winres/icon.ico":     "app/app.ico",
	"cmd/adsbprobe/winres/icon.ico": "app/app.ico",
}

// TestBrandingInUse: a picture replaced in one place only, or edited in place, would leave the program with two
// different marks.
func TestBrandingInUse(t *testing.T) {
	root := filepath.Join("..", "..")
	for used, source := range brandingInUse {
		want, err := os.ReadFile(filepath.Join(root, "branding", filepath.FromSlash(source)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(used)))
		if err != nil {
			t.Error(err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from branding/%s", used, source)
		}
	}
}
