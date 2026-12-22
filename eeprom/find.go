package eeprom

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrNoTool: rtl_eeprom is not installed.
var ErrNoTool = errors.New("rtl_eeprom not found: install the rtl-sdr tools")

// toolName is the program's file name on goos.
func toolName(goos string) string {
	if goos == "windows" {
		return "rtl_eeprom.exe"
	}
	return "rtl_eeprom"
}

// finder holds what Find looks at; tests replace it.
type finder struct {
	goos    string
	env     func(string) string
	exeDir  string
	lookup  func(string) (string, error) // PATH search
	isFile  func(string) bool
	listDir func(string) []string // names of the sub-folders of a folder
}

func realFinder() finder {
	exe, _ := os.Executable()
	return finder{goos: runtime.GOOS, env: os.Getenv, exeDir: filepath.Dir(exe), lookup: exec.LookPath,
		isFile: func(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() },
		listDir: func(p string) []string {
			ents, err := os.ReadDir(p)
			if err != nil {
				return nil
			}
			var out []string
			for _, e := range ents {
				if e.IsDir() {
					out = append(out, e.Name())
				}
			}
			return out
		}}
}

// Find looks for rtl_eeprom: in PATH, next to the running program, then in the folders where the tool is
// usually unpacked or installed (Windows: the folders called rtl-sdr, rtlsdr or similar under the drive root,
// Program Files, the user profile and its Downloads and tools folders; Linux: /usr/local/bin, /opt/rtl-sdr
// and the user's bin folders). extra are folders the host adds first. It returns the full path.
func Find(extra ...string) (string, error) { return realFinder().find(extra) }

func (f finder) find(extra []string) (string, error) {
	name := toolName(f.goos)
	for _, d := range extra {
		if d != "" && f.isFile(filepath.Join(d, name)) {
			return filepath.Join(d, name), nil
		}
	}
	if p, err := f.lookup(name); err == nil {
		return p, nil
	}
	if f.exeDir != "" && f.isFile(filepath.Join(f.exeDir, name)) {
		return filepath.Join(f.exeDir, name), nil
	}
	for _, d := range f.knownDirs() {
		if f.isFile(filepath.Join(d, name)) {
			return filepath.Join(d, name), nil
		}
	}
	return "", ErrNoTool
}

// knownDirs are the folders searched after PATH, most likely first.
func (f finder) knownDirs() []string {
	var out []string
	if f.goos != "windows" {
		out = append(out, "/usr/local/bin", "/usr/bin", "/usr/local/sbin", "/usr/sbin", "/opt/rtl-sdr/bin", "/opt/rtlsdr/bin", "/snap/bin")
		if h := f.env("HOME"); h != "" {
			out = append(out, filepath.Join(h, "bin"), filepath.Join(h, ".local", "bin"))
		}
		return out
	}
	// Windows has no install location: the tool comes in a zip that people unpack where they like. Look in the
	// usual places for a folder whose name says rtl-sdr, and in the folders (x64, bin) a release puts it in.
	var bases []string
	for _, v := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramData", "LOCALAPPDATA", "USERPROFILE"} {
		if p := f.env(v); p != "" {
			bases = append(bases, p)
		}
	}
	if sd := f.env("SystemDrive"); sd != "" {
		bases = append(bases, sd+`\`)
	}
	if up := f.env("USERPROFILE"); up != "" {
		bases = append(bases, filepath.Join(up, "Downloads"), filepath.Join(up, "Documents"), filepath.Join(up, "Desktop"))
	}
	for _, b := range bases {
		out = append(out, b)
		for _, sub := range f.listDir(b) {
			l := strings.ToLower(sub)
			if !strings.Contains(l, "rtl") && !strings.Contains(l, "sdr") {
				continue
			}
			p := filepath.Join(b, sub)
			out = append(out, p, filepath.Join(p, "x64"), filepath.Join(p, "bin"), filepath.Join(p, "bin", "x64"))
			for _, inner := range f.listDir(p) { // an unpacked zip: rtl-sdr-release\rtl-sdr-release\x64
				li := strings.ToLower(inner)
				if strings.Contains(li, "rtl") || strings.Contains(li, "x64") || li == "bin" {
					out = append(out, filepath.Join(p, inner), filepath.Join(p, inner, "x64"))
				}
			}
		}
	}
	return out
}

// InstallHint says, for goos ("windows", "linux", "darwin"), where to get rtl_eeprom. The text is English; an
// interface translates it by OS.
func InstallHint(goos string) string {
	switch goos {
	case "windows":
		return "Download the RTL-SDR tools for Windows (the Osmocom \"rtl-sdr-release\" zip or the RTL-SDR Blog \"rtl-sdr-blog\" build), " +
			"unpack it and put rtl_eeprom.exe in PATH or next to this program."
	case "darwin":
		return "Install it with Homebrew: brew install librtlsdr (it includes rtl_eeprom)."
	}
	return "Install the rtl-sdr package: sudo apt install rtl-sdr (Debian, Ubuntu, Raspberry Pi OS), sudo dnf install rtl-sdr (Fedora) or sudo pacman -S rtl-sdr (Arch)."
}

// goosNow is the running system's name.
func goosNow() string { return runtime.GOOS }
