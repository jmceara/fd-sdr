package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// bump advances version/build.num under root and returns the new full version.
// A file that is not a plain number (a merge conflict, for instance) is an
// error: resolve it by keeping the larger number.
func bump(root string) (string, error) {
	base, err := os.ReadFile(filepath.Join(root, "version", "VERSION"))
	if err != nil {
		return "", err
	}
	file := filepath.Join(root, "version", "build.num")
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || n < 0 {
		return "", fmt.Errorf("%s: %q is not a build number", file, strings.TrimSpace(string(raw)))
	}
	n++
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(n)+"\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, file); err != nil {
		return "", err
	}
	return strings.TrimSpace(string(base)) + "." + strconv.Itoa(n), nil
}
