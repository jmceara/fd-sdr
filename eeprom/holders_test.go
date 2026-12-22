package eeprom

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jmceara/fd-sdr/internal/testtmp"
)

func TestMatchProgram(t *testing.T) {
	for _, n := range []string{"dump1090", "dump1090-fa", "DUMP1090.EXE", "readsb", "rtl_tcp.exe", "rtl_fm", "rtl_power", "rtlsdr-airband",
		"SDRSharp.exe", "sdrpp", "gqrx", "acarsdec", "dumpvdl2", "dumphfdl"} {
		if !MatchProgram(n) {
			t.Errorf("%q holds dongles", n)
		}
	}
	for _, n := range []string{"explorer.exe", "bash", "sshd", "some-app-linux-arm64", "chrome.exe", "rtlsomething", "fd-airband", "datalink"} {
		if MatchProgram(n) {
			t.Errorf("%q does not", n)
		}
	}
}

func TestFindHolders_SkipsTheCallerItself(t *testing.T) {
	got := FindHolders([]Proc{{os.Getpid(), "dump1090"}, {10, "readsb"}, {11, "bash"}})
	if len(got) != 1 || got[0].PID != 10 || got[0].Name != "readsb" {
		t.Errorf("%+v", got)
	}
}

func TestParseTasklist(t *testing.T) {
	out := "\"System Idle Process\",\"0\",\"Services\",\"0\",\"8 K\"\r\n\"dump1090.exe\",\"4242\",\"Console\",\"1\",\"20,000 K\"\r\n\"rtl_tcp.exe\",\"77\",\"Console\",\"1\",\"9,000 K\"\r\n"
	got := FindHolders(parseTasklist([]byte(out)))
	if len(got) != 2 || got[0].PID != 4242 || got[1].Name != "rtl_tcp.exe" {
		t.Errorf("%+v", got)
	}
}

func TestParsePS(t *testing.T) {
	got := parsePS("  1 init\n 22 /usr/bin/dump1090-fa\n x bad\n")
	if len(got) != 2 || got[1].Name != "dump1090-fa" || got[1].PID != 22 {
		t.Errorf("%+v", got)
	}
}

func TestProcProcesses_ReadsAProcTree(t *testing.T) {
	root := testtmp.Dir(t)
	mk := func(pid, comm, cmdline string) {
		d := filepath.Join(root, pid)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(d, "comm"), []byte(comm+"\n"), 0o644)
		if cmdline != "" {
			_ = os.WriteFile(filepath.Join(d, "cmdline"), []byte(cmdline), 0o644)
		}
	}
	mk("100", "dump1090-fa", "/usr/bin/dump1090-fa\x00--net\x00")
	mk("101", "rtlsdr-airband-", "/opt/rtlsdr-airband-extra/rtlsdr-airband-new\x00") // comm truncated to 15 characters
	mk("102", "bash", "")
	_ = os.MkdirAll(filepath.Join(root, "self"), 0o755) // not a pid
	got, err := procProcesses(root)
	if err != nil {
		t.Fatal(err)
	}
	names := map[int]string{}
	for _, p := range got {
		names[p.PID] = p.Name
	}
	if names[100] != "dump1090-fa" || names[101] != "rtlsdr-airband-new" || names[102] != "bash" || len(names) != 3 {
		t.Errorf("%v", names)
	}
}

func TestProcesses_ListsTheRunningSystem(t *testing.T) {
	list, err := Processes(t.Context())
	if err != nil {
		t.Skipf("the process list is not readable here: %v", err)
	}
	for _, p := range list {
		if p.PID == os.Getpid() {
			return
		}
	}
	t.Error("the caller's own process is missing from the list")
}
