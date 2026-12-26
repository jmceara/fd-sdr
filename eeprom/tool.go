// Package eeprom renames a dongle: it gives an RTL-SDR its own serial number (and, optionally, manufacturer
// and product strings) by running the external rtl_eeprom tool (part of librtlsdr, GPL: always run as a separate
// process, never linked, ported or copied). Identical dongles ship with the same serial; the serial is the only
// identity that survives moving cables between USB ports, and the way an application is told which dongle to use.
//
// Writing an EEPROM is the one operation of this library that changes the hardware, so it is surrounded by
// safeguards, all enforced here and not left to the interface:
//
//   - the tool must exist (Find); without it nothing can be run;
//   - the dongle must be free: no claim of the application, no known program holding dongles and the dongle
//     must open (Service.Check);
//   - the caller must have passed that check just before and the person must type the confirmation (Service.Apply);
//   - the whole EEPROM is saved to a file first, only the fields asked for are written, and the EEPROM is read
//     back to confirm;
//   - the new serial must not belong to another attached dongle;
//   - the change shows on USB only after unplugging and plugging the dongle (Service.Verify says when it did).
//
// rtl_eeprom -g would write a default configuration to the dongle and -w a whole file: this package never uses them.
package eeprom

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ErrBusy: the dongle is held by another program (rtl_eeprom could not claim its USB interface).
var ErrBusy = errors.New("the dongle is in use by another program")

// ErrNoEEPROM: the receiver has no EEPROM, so its serial cannot be changed.
var ErrNoEEPROM = errors.New("this dongle has no EEPROM: its serial cannot be changed, choose it by its position in the list")

// ErrNoChange: the request would write what the EEPROM already holds.
var ErrNoChange = errors.New("nothing to change: the dongle already has these values")

// Runner runs a program with stdin and returns its combined output.
type Runner func(ctx context.Context, program string, args []string, stdin string) (string, error)

// Tool runs rtl_eeprom.
type Tool struct {
	// Path is the program; empty = Find(ExtraDirs...).
	Path      string
	ExtraDirs []string
	// Run executes it (default: os/exec with the context's deadline). Tests inject a fake here.
	Run Runner
	// Env is added to the program's environment (tests).
	Env []string
	// Timeout bounds each run (default 30 s).
	Timeout time.Duration
}

// Program returns the tool's full path, or ErrNoTool.
func (t Tool) Program() (string, error) {
	if t.Path != "" {
		if t.Run != nil {
			return t.Path, nil
		}
		if _, err := os.Stat(t.Path); err != nil {
			return "", ErrNoTool
		}
		return t.Path, nil
	}
	if t.Run != nil {
		return "rtl_eeprom", nil
	}
	return Find(t.ExtraDirs...)
}

// Available reports whether the tool can be found.
func (t Tool) Available() bool {
	_, err := t.Program()
	return err == nil
}

func (t Tool) run(ctx context.Context, prog string, args []string, stdin string) (string, error) {
	to := t.Timeout
	if to <= 0 {
		to = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	if t.Run != nil {
		return t.Run(ctx, prog, args, stdin)
	}
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.Stdin = strings.NewReader(stdin)
	if len(t.Env) > 0 {
		cmd.Env = append(os.Environ(), t.Env...)
	}
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	err := cmd.Run()
	return b.String(), err
}

// classify turns a failed run into an error: a dongle held elsewhere is ErrBusy.
func classify(what string, err error, out string) error {
	low := strings.ToLower(out)
	if strings.Contains(low, "usb_claim_interface error") || strings.Contains(low, "failed to open rtlsdr device") {
		return fmt.Errorf("%s: %w", what, ErrBusy)
	}
	if strings.Contains(low, "no eeprom has been found") {
		return fmt.Errorf("%s: %w", what, ErrNoEEPROM)
	}
	if strings.Contains(low, "no supported devices found") {
		return fmt.Errorf("%s: no RTL-SDR dongle found", what)
	}
	if err == nil {
		err = errors.New("no valid configuration in the output")
	}
	return fmt.Errorf("%s: %w: %s", what, err, tail(out))
}

// Dump saves the EEPROM of the dongle at librtlsdr index to file and returns what it holds. It only reads.
func (t Tool) Dump(ctx context.Context, index int, file string) (Config, error) {
	if index < 0 {
		return Config{}, fmt.Errorf("eeprom: bad device index %d", index)
	}
	prog, err := t.Program()
	if err != nil {
		return Config{}, err
	}
	out, err := t.run(ctx, prog, []string{"-d", strconv.Itoa(index), "-r", file}, "")
	if err != nil && !dumped(out) {
		return Config{}, classify("reading the EEPROM", err, out)
	}
	c, ok := ParseReport(out)
	if !ok || !fileHasData(file) {
		return Config{}, classify("reading the EEPROM", nil, out)
	}
	return c, nil
}

// Read returns what the EEPROM of the dongle at index holds, without keeping a file.
func (t Tool) Read(ctx context.Context, index int) (Config, error) {
	dir, err := os.MkdirTemp("", "fd-eeprom-")
	if err != nil {
		return Config{}, fmt.Errorf("eeprom: %w", err)
	}
	defer os.RemoveAll(dir)
	return t.Dump(ctx, index, filepath.Join(dir, "dump.bin"))
}

// Change lists the fields to write; an empty one is left as it is.
type Change struct {
	Serial       string
	Manufacturer string
	Product      string
}

func (c Change) empty() bool { return c.Serial == "" && c.Manufacturer == "" && c.Product == "" }

// Write writes the changed fields to the dongle at index. rtl_eeprom keeps every other field as it was. The
// caller has saved a backup and checked that the dongle is free.
func (t Tool) Write(ctx context.Context, index int, c Change) error {
	if index < 0 {
		return fmt.Errorf("eeprom: bad device index %d", index)
	}
	if c.Serial != "" && !ValidSerial(c.Serial) {
		return ErrBadSerial
	}
	for _, s := range []string{c.Manufacturer, c.Product} {
		if s != "" && !ValidText(s) {
			return ErrBadText
		}
	}
	if c.empty() {
		return ErrNoChange
	}
	prog, err := t.Program()
	if err != nil {
		return err
	}
	args := []string{"-d", strconv.Itoa(index)}
	if c.Manufacturer != "" {
		args = append(args, "-m", c.Manufacturer)
	}
	if c.Product != "" {
		args = append(args, "-p", c.Product)
	}
	if c.Serial != "" {
		args = append(args, "-s", c.Serial)
	}
	out, err := t.run(ctx, prog, args, "y\n")
	if err != nil || !strings.Contains(strings.ToLower(out), "successfully written") {
		return classify("writing the EEPROM", err, out)
	}
	return nil
}

func fileHasData(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

// BackupName is the file name of a backup of the dongle with serial, taken at when.
func BackupName(when time.Time, serial string, index int) string {
	if serial == "" {
		serial = "noserial"
	}
	return "eeprom-" + when.UTC().Format("20060102-150405") + "-" + serial + "-dev" + strconv.Itoa(index) + ".bin"
}

// BackupPath joins dir and BackupName.
func BackupPath(dir string, when time.Time, serial string, index int) string {
	return filepath.Join(dir, BackupName(when, serial, index))
}
