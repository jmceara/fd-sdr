package eeprom

import (
	"bytes"
	"context"
	"encoding/csv"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Proc is a running program.
type Proc struct {
	PID  int
	Name string
}

// Holder is a running program that normally holds a dongle open. It may hold another dongle than the one asked
// about (the system does not tell which), so the application refuses the rename while one runs: renaming a dongle
// under a decoder that is reading it ends the decoder.
type Holder struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
}

// programs are the programs known to open RTL-SDR dongles: names without ".exe", compared in lower case.
// A name ending in "*" is a prefix.
var programs = []string{
	"dump1090*", "readsb", "rtl_*", "rtlsdr-airband", "rtl-airband", "sdrpp", "sdr++", "sdrsharp", "gqrx", "cubicsdr",
	"hdsdr", "sdrangel", "sdruno", "acarsdec", "dumpvdl2", "dumphfdl", "vdlm2dec", "rtl433", "multimon-ng", "welle-cli",
	"fr24feed", "pfclient", "airspy_*", "gnuradio-companion", "openwebrx", "soapy_server*", "soapysdrserver",
	"sdrtrunk", "trunk-recorder", "tetra-rx", "rtlsdr-scanner", "rtlamr", "ais-catcher", "aiscatcher", "dump978*",
	"gr-air-modes", "modesdeco", "adsbscope", "planeplotter", "virtualradar",
}

// MatchProgram reports whether a process name is one of the programs known to hold dongles.
func MatchProgram(name string) bool {
	n := strings.ToLower(strings.TrimSuffix(strings.ToLower(name), ".exe"))
	for _, p := range programs {
		if pre, ok := strings.CutSuffix(p, "*"); ok {
			if strings.HasPrefix(n, pre) {
				return true
			}
		} else if n == p {
			return true
		}
	}
	return false
}

// Processes lists the running programs (Linux: /proc; Windows: tasklist; elsewhere: ps).
func Processes(ctx context.Context) ([]Proc, error) {
	switch runtime.GOOS {
	case "linux":
		return procProcesses("/proc")
	case "windows":
		out, err := exec.CommandContext(ctx, "tasklist", "/FO", "CSV", "/NH").Output()
		if err != nil {
			return nil, err
		}
		return parseTasklist(out), nil
	}
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,comm=").Output()
	if err != nil {
		return nil, err
	}
	return parsePS(string(out)), nil
}

// procProcesses reads a /proc tree: each numbered folder's comm (15 characters at most, so the first word of
// cmdline is read too: it carries the whole name of a long program).
func procProcesses(root string) ([]Proc, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []Proc
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join(root, e.Name())
		comm, err := os.ReadFile(filepath.Join(dir, "comm"))
		if err != nil {
			continue // gone, or not ours to read
		}
		name := strings.TrimSpace(string(comm))
		if cl, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
			if first, _, _ := bytes.Cut(cl, []byte{0}); len(first) > 0 {
				if base := filepath.Base(string(first)); len(base) > len(name) && strings.HasPrefix(base, name) {
					name = base
				}
			}
		}
		out = append(out, Proc{PID: pid, Name: name})
	}
	return out, nil
}

func parseTasklist(b []byte) []Proc {
	recs, err := csv.NewReader(bytes.NewReader(b)).ReadAll()
	if err != nil {
		return nil
	}
	var out []Proc
	for _, r := range recs {
		if len(r) < 2 {
			continue
		}
		pid, err := strconv.Atoi(r[1])
		if err != nil {
			continue
		}
		out = append(out, Proc{PID: pid, Name: r[0]})
	}
	return out
}

func parsePS(s string) []Proc {
	var out []Proc
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		out = append(out, Proc{PID: pid, Name: filepath.Base(strings.Join(f[1:], " "))})
	}
	return out
}

// FindHolders returns the processes of list, other than the caller's own, that normally hold dongles.
func FindHolders(list []Proc) []Holder {
	self := os.Getpid()
	var out []Holder
	for _, p := range list {
		if p.PID != self && MatchProgram(p.Name) {
			out = append(out, Holder{PID: p.PID, Name: p.Name})
		}
	}
	return out
}
