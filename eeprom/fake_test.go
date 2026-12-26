package eeprom

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jmceara/fd-sdr/internal/testtmp"
)

// The fake rtl_eeprom is this test binary run again with FD_FAKE_EEPROM set: it behaves like the real tool (output
// format copied from a real run) on a few dongles whose state lives in a JSON file. Nothing here touches hardware.

const fakeEnv = "FD_FAKE_EEPROM"

func TestMain(m *testing.M) {
	if st := os.Getenv(fakeEnv); st != "" {
		os.Exit(fakeMain(st, os.Args[1:], os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

type fakeUnit struct {
	Manufacturer string `json:"manufacturer"`
	Product      string `json:"product"`
	Serial       string `json:"serial"`
	Busy         bool   `json:"busy,omitempty"`
}

type fakeState struct {
	Units     []fakeUnit `json:"units"`
	Calls     [][]string `json:"calls"`
	Forbidden []string   `json:"forbidden,omitempty"`
	// FailWrite makes a write end with an error; Garble makes it succeed but store another serial.
	FailWrite bool `json:"fail_write,omitempty"`
	Garble    bool `json:"garble,omitempty"`
	// NoEEPROM lists the units without an EEPROM.
	NoEEPROM []int `json:"no_eeprom,omitempty"`
}

func report(u fakeUnit) string {
	return "__________________________________________\n" +
		"Vendor ID:\t\t0x0bda\nProduct ID:\t\t0x2838\nManufacturer:\t\t" + u.Manufacturer + "\nProduct:\t\t" + u.Product +
		"\nSerial number:\t\t" + u.Serial + "\nSerial number enabled:\tyes\nBias Tee always on:\tno\nRemote wakeup enabled:\tno\n" +
		"__________________________________________\n"
}

func fakeMain(statePath string, args []string, in *os.File, out *os.File) int {
	b, err := os.ReadFile(statePath)
	if err != nil {
		fmt.Fprintln(out, "fake: no state:", err)
		return 2
	}
	var st fakeState
	_ = json.Unmarshal(b, &st)
	save := func() { nb, _ := json.Marshal(st); _ = os.WriteFile(statePath, nb, 0o600) }
	st.Calls = append(st.Calls, args)
	defer save()

	idx, dump := 0, ""
	var set fakeUnit
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-d":
			i++
			idx, _ = strconv.Atoi(args[i])
		case "-r":
			i++
			dump = args[i]
		case "-s":
			i++
			set.Serial = args[i]
		case "-m":
			i++
			set.Manufacturer = args[i]
		case "-p":
			i++
			set.Product = args[i]
		case "-w", "-g", "-b":
			st.Forbidden = append(st.Forbidden, args[i])
			i++
			return 3
		}
	}
	fmt.Fprintf(out, "Found %d device(s):\n", len(st.Units))
	for i := range st.Units {
		fmt.Fprintf(out, "  %d:  Generic RTL2832U OEM\n", i)
	}
	if idx >= len(st.Units) {
		fmt.Fprintf(out, "\nNo matching devices found.\n")
		return 1
	}
	u := &st.Units[idx]
	fmt.Fprintf(out, "\nUsing device %d: Generic RTL2832U OEM\n", idx)
	if u.Busy {
		fmt.Fprintf(out, "usb_claim_interface error -6\nFailed to open rtlsdr device #%d.\n", idx)
		return 1
	}
	if slices.Contains(st.NoEEPROM, idx) {
		fmt.Fprintf(out, "Found Rafael Micro R820T tuner\n\nNo EEPROM has been found.\n")
		return 253
	}
	fmt.Fprintf(out, "Found Rafael Micro R820T tuner\n\nCurrent configuration:\n%s", report(*u))
	if dump != "" {
		if err := os.WriteFile(dump, []byte(strings.Repeat("\x28", 256)), 0o600); err != nil {
			fmt.Fprintln(out, "cannot write", dump)
			return 1
		}
		fmt.Fprintf(out, "\nDump to %s successful.\n", dump)
		return 1 // like the real tool
	}
	n := *u
	if set.Serial != "" {
		n.Serial = set.Serial
	}
	if set.Manufacturer != "" {
		n.Manufacturer = set.Manufacturer
	}
	if set.Product != "" {
		n.Product = set.Product
	}
	fmt.Fprintf(out, "\nNew configuration:\n%sWrite new configuration to device [y/n]? ", report(n))
	line, _ := bufio.NewReader(in).ReadString('\n')
	if !strings.HasPrefix(strings.TrimSpace(line), "y") {
		fmt.Fprintln(out, "\nAborted.")
		return 1
	}
	if st.FailWrite {
		fmt.Fprintln(out, "\nError while writing EEPROM: -1")
		return 1
	}
	if st.Garble {
		n.Serial = "GARBLED1"
	}
	*u = n
	fmt.Fprintln(out, "\nConfiguration successfully written.\nPlease replug the device for changes to take effect.")
	return 0
}

// fake is a fake rtl_eeprom with its state file.
type fake struct {
	t    *testing.T
	path string
	mu   sync.Mutex
}

func newFake(t *testing.T, units ...fakeUnit) *fake {
	t.Helper()
	f := &fake{t: t, path: filepath.Join(testtmp.Dir(t), "state.json")}
	f.set(fakeState{Units: units})
	return f
}

func (f *fake) set(st fakeState) {
	b, _ := json.Marshal(st)
	if err := os.WriteFile(f.path, b, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fake) state() fakeState {
	var st fakeState
	b, err := os.ReadFile(f.path)
	if err != nil {
		f.t.Fatal(err)
	}
	_ = json.Unmarshal(b, &st)
	return st
}

func (f *fake) update(fn func(*fakeState)) {
	st := f.state()
	fn(&st)
	f.set(st)
}

// tool is the test binary itself, told to act as rtl_eeprom.
func (f *fake) tool() Tool {
	exe, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	return Tool{Path: exe, Env: []string{fakeEnv + "=" + f.path}}
}

var _ = context.Background
