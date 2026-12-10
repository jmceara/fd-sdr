package diag

import (
	"bytes"
	"context"
	"debug/elf"
	"debug/pe"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// System is what the diagnostics ask of the computer; tests replace it. A nil field means the real thing.
type System struct {
	OS, Arch string
	Getenv   func(string) string
	Exists   func(path string) bool                                                 // a regular file
	FileArch func(path string) (string, error)                                      // "amd64", "386", "arm64", "arm"
	ReadFile func(path string) ([]byte, error)                                      // sysfs attributes
	ReadDir  func(path string) ([]string, error)                                    // names in a directory
	Readlink func(path string) (string, error)                                      // sysfs driver links
	Run      func(ctx context.Context, name string, args ...string) (string, error) // output of a program
}

func (s System) withDefaults() System {
	if s.OS == "" {
		s.OS = runtime.GOOS
	}
	if s.Arch == "" {
		s.Arch = runtime.GOARCH
	}
	if s.Getenv == nil {
		s.Getenv = os.Getenv
	}
	if s.Exists == nil {
		s.Exists = func(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }
	}
	if s.FileArch == nil {
		s.FileArch = fileArch
	}
	if s.ReadFile == nil {
		s.ReadFile = os.ReadFile
	}
	if s.ReadDir == nil {
		s.ReadDir = func(p string) ([]string, error) {
			es, err := os.ReadDir(p)
			var out []string
			for _, e := range es {
				out = append(out, e.Name())
			}
			return out, err
		}
	}
	if s.Readlink == nil {
		s.Readlink = os.Readlink
	}
	if s.Run == nil {
		s.Run = func(ctx context.Context, name string, args ...string) (string, error) {
			var out bytes.Buffer
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdout = &out
			err := cmd.Run()
			return out.String(), err
		}
	}
	return s
}

// fileArch reads the architecture a Windows DLL or a Linux shared object was built for.
func fileArch(path string) (string, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".dll":
		f, err := pe.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		switch f.Machine {
		case pe.IMAGE_FILE_MACHINE_AMD64:
			return "amd64", nil
		case pe.IMAGE_FILE_MACHINE_I386:
			return "386", nil
		case pe.IMAGE_FILE_MACHINE_ARM64:
			return "arm64", nil
		}
		return fmt.Sprintf("machine 0x%x", uint16(f.Machine)), nil
	}
	if strings.Contains(filepath.Base(path), ".so") {
		f, err := elf.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		switch f.Machine {
		case elf.EM_X86_64:
			return "amd64", nil
		case elf.EM_386:
			return "386", nil
		case elf.EM_AARCH64:
			return "arm64", nil
		case elf.EM_ARM:
			return "arm", nil
		}
		return f.Machine.String(), nil
	}
	return "", nil
}

func (s System) environment() []string {
	out := []string{"os/arch: " + s.OS + "/" + s.Arch}
	for _, k := range []string{"LOCALAPPDATA", "PATH", "LD_LIBRARY_PATH", "SOAPY_SDR_PLUGIN_PATH"} {
		if v := s.Getenv(k); v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// USBNode is one plugged USB device node of a known SDR family.
type USBNode struct {
	ID      string `json:"id"`      // the system's name for it
	VIDPID  string `json:"vidpid"`  // "0bda:2838", lower case
	Service string `json:"service"` // Windows: the driver service (WinUSB, usbccgp, RTL2832UUSB); Linux: the kernel driver
	Problem int    `json:"problem"` // Windows ConfigManager error code, 0 = none
}

func (s System) usbNodes(ctx context.Context, ids []string) ([]USBNode, error) {
	switch s.OS {
	case "windows":
		return windowsNodes(ctx, s, ids)
	case "linux":
		return linuxNodes(s, ids)
	}
	return nil, nil
}

func windowsNodes(ctx context.Context, s System, ids []string) ([]USBNode, error) {
	var pats []string
	for _, id := range ids {
		if v, p, ok := strings.Cut(id, ":"); ok {
			pats = append(pats, "VID_"+strings.ToUpper(v)+"&PID_"+strings.ToUpper(p))
		}
	}
	if len(pats) == 0 {
		return nil, nil
	}
	script := "Get-CimInstance Win32_PnPEntity | Where-Object { $_.PNPDeviceID -match '" + strings.Join(pats, "|") +
		"' } | ForEach-Object { $_.PNPDeviceID + '|' + $_.Service + '|' + $_.ConfigManagerErrorCode }"
	out, err := s.Run(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	if err != nil && strings.TrimSpace(out) == "" {
		return nil, err
	}
	return parseWindowsNodes(out, ids), nil
}

// parseWindowsNodes reads lines "PNPDeviceID|Service|ErrorCode".
func parseWindowsNodes(out string, ids []string) []USBNode {
	var nodes []USBNode
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) < 2 {
			continue
		}
		up := strings.ToUpper(f[0])
		for _, id := range ids {
			v, p, _ := strings.Cut(id, ":")
			if strings.Contains(up, "VID_"+strings.ToUpper(v)+"&PID_"+strings.ToUpper(p)) {
				n := USBNode{ID: up, VIDPID: id, Service: f[1]}
				if len(f) > 2 {
					n.Problem, _ = strconv.Atoi(strings.TrimSpace(f[2]))
				}
				nodes = append(nodes, n)
				break
			}
		}
	}
	return nodes
}

// winUSBProblems returns the nodes that carry the radio and have another driver than WinUSB. A composite dongle
// shows a parent node (usbccgp) and one node per interface; only interface 0 carries the radio.
func winUSBProblems(nodes []USBNode) []USBNode {
	var bad []USBNode
	for _, n := range radioNodes(nodes) {
		if !strings.EqualFold(n.Service, "WinUSB") {
			bad = append(bad, n)
		}
	}
	return bad
}

// radioNodes are the nodes that matter for the radio: interface 0 of a composite dongle (the parent and the other
// interfaces, which never carry the radio and may have no driver at all, are left out) plus any dongle that is a
// single node. Without a composite dongle that is every node.
func radioNodes(nodes []USBNode) []USBNode {
	relevant := nodes
	var first []USBNode
	for _, n := range nodes {
		if strings.Contains(n.ID, "&MI_00") {
			first = append(first, n)
		}
	}
	if len(first) > 0 {
		relevant = first
		for _, n := range nodes { // another dongle may be a single node without interfaces
			if !strings.Contains(n.ID, "&MI_") && !strings.EqualFold(n.Service, "usbccgp") {
				relevant = append(relevant, n)
			}
		}
	}
	return relevant
}

const sysUSB = "/sys/bus/usb/devices"

func linuxNodes(s System, ids []string) ([]USBNode, error) {
	names, err := s.ReadDir(sysUSB)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var nodes []USBNode
	for _, name := range names {
		if strings.Contains(name, ":") {
			continue // an interface: read with its device
		}
		v, err1 := s.ReadFile(sysUSB + "/" + name + "/idVendor")
		p, err2 := s.ReadFile(sysUSB + "/" + name + "/idProduct")
		if err1 != nil || err2 != nil {
			continue
		}
		vp := strings.ToLower(strings.TrimSpace(string(v)) + ":" + strings.TrimSpace(string(p)))
		if !contains(ids, vp) {
			continue
		}
		n := USBNode{ID: name, VIDPID: vp}
		if l, err := s.Readlink(sysUSB + "/" + name + ":1.0/driver"); err == nil {
			n.Service = filepath.Base(strings.ReplaceAll(l, "\\", "/"))
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}
