package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestWinResFilesPresent: every command has its icon, its VERSIONINFO description and the generated resource
// the Go linker embeds in the Windows executable.
func TestWinResFilesPresent(t *testing.T) {
	for _, app := range winresApps {
		dir := filepath.Join("..", "..", "cmd", app)
		raw, err := os.ReadFile(filepath.Join(dir, "winres", "versioninfo.json"))
		if err != nil {
			t.Fatal(err)
		}
		var vi struct {
			IconPath       string
			StringFileInfo map[string]string
		}
		if err := json.Unmarshal(raw, &vi); err != nil {
			t.Fatal(err)
		}
		if vi.StringFileInfo["FileDescription"] == "" || vi.StringFileInfo["ProductName"] == "" {
			t.Errorf("%s: name or description missing in versioninfo.json", app)
		}
		for _, f := range []string{filepath.Join("winres", vi.IconPath), "resource_windows_amd64.syso"} {
			if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.Size() == 0 {
				t.Errorf("%s: %s missing or empty: %v", app, f, err)
			}
		}
	}
}
