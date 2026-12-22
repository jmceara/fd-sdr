package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// winresApps are the commands that carry a Windows icon and VERSIONINFO resource: cmd/<app>/winres holds the
// icon and versioninfo.json, cmd/<app>/resource_windows_amd64.syso is what the Go linker picks up.
var winresApps = []string{"sdrprobe", "iqrec", "adsbprobe"}

// refreshWinRes regenerates every resource_windows_amd64.syso with the version just advanced (v is
// "major.minor.patch.build"). It needs the goversioninfo tool; without it the committed .syso files are kept
// (they show the icon, with the version of the moment they were generated) and the build goes on.
func refreshWinRes(root, v string) {
	if _, err := exec.LookPath("goversioninfo"); err != nil {
		fmt.Fprintln(os.Stderr, "dev: goversioninfo not found, keeping the committed Windows resources")
		return
	}
	p := strings.Split(v, ".")
	if len(p) != 4 {
		return
	}
	for _, app := range winresApps {
		dir, _ := filepath.Abs(filepath.Join(root, "cmd", app)) // the tool runs elsewhere: absolute paths
		cmd := exec.Command("goversioninfo",
			"-ver-major", p[0], "-ver-minor", p[1], "-ver-patch", p[2], "-ver-build", p[3],
			"-product-ver-major", p[0], "-product-ver-minor", p[1], "-product-ver-patch", p[2], "-product-ver-build", p[3],
			"-file-version", v, "-product-version", v,
			"-o", filepath.Join(dir, "resource_windows_amd64.syso"), "versioninfo.json")
		cmd.Dir = filepath.Join(dir, "winres") // IconPath is relative to the working directory
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "dev: goversioninfo %s: %v\n%s", app, err, out)
		}
	}
}
