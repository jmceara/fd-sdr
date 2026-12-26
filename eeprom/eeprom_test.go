package eeprom

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/device"
	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/internal/testtmp"
)

func TestValidSerial(t *testing.T) {
	for _, s := range []string{"1", "00000001", "AB000002", "abcdefgh"} {
		if !ValidSerial(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range []string{"", "123456789", "a b", "-d", "a;b", "é1", "a\n", "../x"} {
		if ValidSerial(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
}

func TestValidText(t *testing.T) {
	for _, s := range []string{"Realtek", "RTL-SDR Blog", "SAT_54W_BEACON", "a", "ADS-B 1090.1"} {
		if !ValidText(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range []string{"", " lead", "trail ", strings.Repeat("a", 25), "semi;colon", "quo\"te", "ç", "-w"[:0] + "a\tb"} {
		if ValidText(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
	if !ValidText(strings.Repeat("a", 24)) {
		t.Error("24 characters fit")
	}
}

// A real run on a Raspberry Pi 4 (the serial is that of a bench dongle).
const realRun = `Found 1 device(s):
  0:  Generic RTL2832U OEM

Using device 0: Generic RTL2832U OEM
Found Rafael Micro R820T tuner

Current configuration:
__________________________________________
Vendor ID:		0x0bda
Product ID:		0x2838
Manufacturer:		Realtek
Product:		SAT_54W_BEACON
Serial number:		00000020
Serial number enabled:	yes
Bias Tee always on:	no
Remote wakeup enabled:	no
__________________________________________

Dump to /home/x/orig.bin successful.
`

func TestParseReport_RealOutput(t *testing.T) {
	c, ok := ParseReport(realRun)
	if !ok || c.Serial != "00000020" || c.Manufacturer != "Realtek" || c.Product != "SAT_54W_BEACON" || !c.SerialEnabled || c.BiasTeeOn || c.VendorID != "0x0bda" {
		t.Errorf("parsed %+v ok=%v", c, ok)
	}
	if !dumped(realRun) {
		t.Error("dumped() should recognise the dump line")
	}
	if _, ok := ParseReport("usb_claim_interface error -6\nFailed to open rtlsdr device #0.\n"); ok {
		t.Error("a failed open has no configuration")
	}
}

func TestParseReport_ReadsTheCurrentBlockNotTheNewOne(t *testing.T) {
	out := "Current configuration:\nSerial number:\t\tOLD\nNew configuration:\nSerial number:\t\tNEW\n"
	if c, _ := ParseReport(out); c.Serial != "OLD" {
		t.Errorf("serial %q", c.Serial)
	}
}

func TestParseReport_WindowsLineEndings(t *testing.T) {
	c, ok := ParseReport(strings.ReplaceAll(realRun, "\n", "\r\n"))
	if !ok || c.Serial != "00000020" || c.Product != "SAT_54W_BEACON" {
		t.Errorf("%+v %v", c, ok)
	}
}

// ---- discovery ----------------------------------------------------------------------------------------------------

func testFinder(goos string, files ...string) finder {
	have := map[string]bool{}
	for _, f := range files {
		have[filepath.Clean(f)] = true
	}
	dirs := map[string][]string{
		`C:\`:                               {"Windows", "rtl-sdr-release", "Program Files"},
		`C:\Users\x\Downloads`:              {"rtl-sdr-blog", "other"},
		`C:\Users\x\Downloads\rtl-sdr-blog`: {"x64"},
	}
	return finder{goos: goos, exeDir: filepath.FromSlash("/app"),
		env: func(k string) string {
			return map[string]string{"USERPROFILE": `C:\Users\x`, "SystemDrive": "C:", "HOME": "/home/x"}[k]
		},
		lookup: func(name string) (string, error) {
			for f := range have {
				if f == filepath.Clean("/path/"+name) {
					return f, nil
				}
			}
			return "", errors.New("not in PATH")
		},
		isFile:  func(p string) bool { return have[filepath.Clean(p)] },
		listDir: func(p string) []string { return dirs[p] }}
}

func TestFind(t *testing.T) {
	cases := []struct {
		name  string
		goos  string
		files []string
		extra []string
		want  string
	}{
		{"path first", "linux", []string{"/path/rtl_eeprom", "/usr/local/bin/rtl_eeprom"}, nil, "/path/rtl_eeprom"},
		{"extra folder before path", "linux", []string{"/path/rtl_eeprom", "/opt/mine/rtl_eeprom"}, []string{"/opt/mine"}, "/opt/mine/rtl_eeprom"},
		{"next to the program", "linux", []string{"/app/rtl_eeprom"}, nil, "/app/rtl_eeprom"},
		{"linux known folder", "linux", []string{"/usr/local/bin/rtl_eeprom"}, nil, "/usr/local/bin/rtl_eeprom"},
		{"linux home bin", "linux", []string{"/home/x/.local/bin/rtl_eeprom"}, nil, "/home/x/.local/bin/rtl_eeprom"},
		{"windows unpacked zip on the drive root", "windows", []string{`C:\rtl-sdr-release\x64\rtl_eeprom.exe`}, nil, `C:\rtl-sdr-release\x64\rtl_eeprom.exe`},
		{"windows downloads", "windows", []string{`C:\Users\x\Downloads\rtl-sdr-blog\x64\rtl_eeprom.exe`}, nil, `C:\Users\x\Downloads\rtl-sdr-blog\x64\rtl_eeprom.exe`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.goos == "windows" && filepath.Separator != '\\' {
				t.Skip("Windows paths")
			}
			got, err := testFinder(c.goos, c.files...).find(c.extra)
			if err != nil || filepath.Clean(got) != filepath.Clean(c.want) {
				t.Errorf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestFind_NotFound(t *testing.T) {
	if _, err := testFinder("linux").find(nil); !errors.Is(err, ErrNoTool) {
		t.Errorf("err %v", err)
	}
}

func TestInstallHint(t *testing.T) {
	for goos, want := range map[string]string{"windows": "rtl_eeprom.exe", "linux": "apt install rtl-sdr", "darwin": "brew install librtlsdr"} {
		if h := InstallHint(goos); !strings.Contains(h, want) {
			t.Errorf("%s: %q lacks %q", goos, h, want)
		}
	}
}

// ---- running the tool (real exec of the fake) ---------------------------------------------------------------------

func TestTool_ReadAndDump_ThroughExec(t *testing.T) {
	f := newFake(t, fakeUnit{"Realtek", "RTL2838UHIDIR", "00000001", false})
	c, err := f.tool().Read(context.Background(), 0)
	if err != nil || c.Serial != "00000001" || c.Product != "RTL2838UHIDIR" {
		t.Fatalf("read %+v %v", c, err)
	}
	file := filepath.Join(testtmp.Dir(t), "d.bin")
	if _, err := f.tool().Dump(context.Background(), 0, file); err != nil || !fileHasData(file) {
		t.Fatalf("dump %v", err)
	}
	if _, err := f.tool().Read(context.Background(), 5); err == nil {
		t.Error("an absent dongle must be an error")
	}
}

func TestTool_BusyDongleIsErrBusy(t *testing.T) {
	f := newFake(t, fakeUnit{"Realtek", "X", "00000001", true})
	_, err := f.tool().Read(context.Background(), 0)
	if !errors.Is(err, ErrBusy) {
		t.Errorf("err %v", err)
	}
}

func TestTool_WriteSendsOnlyTheChangedFields(t *testing.T) {
	f := newFake(t, fakeUnit{"Realtek", "RTL2838UHIDIR", "00000001", false})
	if err := f.tool().Write(context.Background(), 0, Change{Serial: "AB000002"}); err != nil {
		t.Fatal(err)
	}
	st := f.state()
	if st.Units[0].Serial != "AB000002" || st.Units[0].Product != "RTL2838UHIDIR" {
		t.Errorf("state %+v", st.Units[0])
	}
	if got := st.Calls[len(st.Calls)-1]; !slices.Equal(got, []string{"-d", "0", "-s", "AB000002"}) {
		t.Errorf("args %v", got)
	}
	if err := f.tool().Write(context.Background(), 0, Change{}); !errors.Is(err, ErrNoChange) {
		t.Errorf("empty change: %v", err)
	}
	if err := f.tool().Write(context.Background(), 0, Change{Serial: "bad serial"}); !errors.Is(err, ErrBadSerial) {
		t.Errorf("bad serial: %v", err)
	}
	if err := f.tool().Write(context.Background(), 0, Change{Product: "-w x"[:0] + "a;b"}); !errors.Is(err, ErrBadText) {
		t.Errorf("bad text: %v", err)
	}
}

func TestTool_MissingProgram(t *testing.T) {
	tool := Tool{Path: filepath.Join(testtmp.Dir(t), "nope")}
	if tool.Available() {
		t.Error("a missing file is not available")
	}
	if _, err := tool.Read(context.Background(), 0); !errors.Is(err, ErrNoTool) {
		t.Errorf("err %v", err)
	}
}

// ---- the service ----------------------------------------------------------------------------------------------------

type rig struct {
	t       *testing.T
	f       *fake
	units   []Unit
	holders []Holder
	probe   error
	probes  int
	renamed [][2]string
	svc     *Service
	now     time.Time
	rescans int
	release func(Unit) error
}

func newRig(t *testing.T, fu ...fakeUnit) *rig {
	r := &rig{t: t, f: newFake(t, fu...), now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	for i, u := range fu {
		r.units = append(r.units, Unit{Index: i, Serial: u.Serial, Name: u.Manufacturer + " " + u.Product})
	}
	r.svc = &Service{Tool: r.f.tool(), Dir: filepath.Join(testtmp.Dir(t), "backup"),
		Units:   func() []Unit { return slices.Clone(r.units) },
		Rescan:  func(context.Context) { r.rescans++ },
		Probe:   func(context.Context, int) error { r.probes++; return r.probe },
		Holders: func(context.Context) ([]Holder, error) { return r.holders, nil },
		OnRenamed: func(o, n string) []string {
			r.renamed = append(r.renamed, [2]string{o, n})
			return []string{"source " + o + " -> " + n}
		},
		Now: func() time.Time { return r.now }, GOOS: "linux"}
	return r
}

func two(t *testing.T) *rig {
	return newRig(t, fakeUnit{"Realtek", "RTL2838UHIDIR", "00000001", false}, fakeUnit{"Realtek", "SAT_BEACON", "00000020", false})
}

func TestCheck_FreeDongleGivesATicketAndTheCurrentEEPROM(t *testing.T) {
	r := two(t)
	res, err := r.svc.Check(context.Background(), CheckRequest{Index: 1, Serial: "00000020"})
	if err != nil || !res.Free || res.Token == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if res.Current == nil || res.Current.Product != "SAT_BEACON" || !slices.Equal(res.Taken, []string{"00000001"}) {
		t.Errorf("%+v", res)
	}
	if r.probes != 1 {
		t.Errorf("the dongle must be opened once to prove it is free, probes=%d", r.probes)
	}
	// the read-only check never writes
	for _, c := range r.f.state().Calls {
		if slices.Contains(c, "-s") || slices.Contains(c, "-m") || slices.Contains(c, "-p") {
			t.Errorf("Check wrote: %v", c)
		}
	}
}

func TestCheck_RefusesWhenTheApplicationHoldsIt(t *testing.T) {
	r := two(t)
	r.units[0].Owner = "airband"
	res, err := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001"})
	if err != nil || res.Free || res.Token != "" || len(res.Busy) != 1 || res.Busy[0].Kind != "claim" || res.Busy[0].Owner != "airband" {
		t.Fatalf("%+v %v", res, err)
	}
	if res.CanRelease {
		t.Error("no way to release was given")
	}
	if r.probes != 0 {
		t.Error("a dongle known to be held is not opened")
	}
}

func TestCheck_RefusesWhenAKnownProgramRuns(t *testing.T) {
	r := two(t)
	r.holders = []Holder{{PID: 4242, Name: "dump1090-fa"}}
	res, _ := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001"})
	if res.Free || len(res.Busy) != 1 || res.Busy[0].Kind != "process" || res.Busy[0].PID != 4242 {
		t.Fatalf("%+v", res)
	}
}

func TestCheck_RefusesWhenTheDongleDoesNotOpen(t *testing.T) {
	r := two(t)
	r.probe = ErrBusy
	res, _ := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001"})
	if res.Free || len(res.Busy) != 1 || res.Busy[0].Kind != "open" {
		t.Fatalf("%+v", res)
	}
}

func TestCheck_RefusesWhenTheToolLosesTheRace(t *testing.T) {
	r := two(t)
	r.f.update(func(s *fakeState) { s.Units[0].Busy = true })
	res, err := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001"})
	if err != nil || res.Free || len(res.Busy) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestCheck_WithoutTheToolNothingRuns(t *testing.T) {
	r := two(t)
	r.svc.Tool = Tool{Path: filepath.Join(testtmp.Dir(t), "absent")}
	if _, err := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001"}); !errors.Is(err, ErrNoTool) {
		t.Errorf("err %v", err)
	}
	if st := r.svc.Status(); st.Available || st.Hint == "" || st.OS != "linux" {
		t.Errorf("status %+v", st)
	}
}

func TestCheck_TheListChangedUnderTheInterface(t *testing.T) {
	r := two(t)
	if _, err := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "SOMETHING"}); !errors.Is(err, ErrMismatch) {
		t.Errorf("another serial at that index: %v", err)
	}
	if _, err := r.svc.Check(context.Background(), CheckRequest{Index: 7, Serial: "00000001"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("absent index: %v", err)
	}
	// the list says 00000001 but the EEPROM at that index holds another: the indexes of the library moved
	r.f.update(func(s *fakeState) { s.Units[0], s.Units[1] = s.Units[1], s.Units[0] })
	if _, err := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001"}); !errors.Is(err, ErrMismatch) {
		t.Errorf("EEPROM of another dongle: %v", err)
	}
}

func TestCheck_ReleaseStopsOurOwnModule(t *testing.T) {
	r := two(t)
	r.units[0].Owner, r.units[0].Ours = "airband", true
	r.svc.Release = func(_ context.Context, u Unit) error {
		r.units[u.Index].Owner, r.units[u.Index].Ours = "", false
		return nil
	}
	res, _ := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001"})
	if res.Free || !res.CanRelease {
		t.Fatalf("the first answer must offer the release: %+v", res)
	}
	res, err := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001", Release: true})
	if err != nil || !res.Free || res.Token == "" {
		t.Fatalf("after the release: %+v %v", res, err)
	}
}

func TestCheck_ReleaseFailureIsReported(t *testing.T) {
	r := two(t)
	r.units[0].Owner, r.units[0].Ours = "airband", true
	r.svc.Release = func(context.Context, Unit) error { return errors.New("cannot stop") }
	res, _ := r.svc.Check(context.Background(), CheckRequest{Index: 0, Serial: "00000001", Release: true})
	if res.Free || res.Busy[0].Detail != "cannot stop" {
		t.Errorf("%+v", res)
	}
}

func (r *rig) ticket(index int) string {
	r.t.Helper()
	res, err := r.svc.Check(context.Background(), CheckRequest{Index: index, Serial: r.units[index].Serial})
	if err != nil || !res.Free {
		r.t.Fatalf("check: %+v %v", res, err)
	}
	return res.Token
}

func TestApply_BacksUpWritesOnlyWhatChangedAndReadsBack(t *testing.T) {
	r := two(t)
	res, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ADSB0001", Confirm: "ADSB0001"})
	if err != nil {
		t.Fatal(err)
	}
	if res.OldSerial != "00000020" || res.Serial != "ADSB0001" || !res.Replug || !fileHasData(res.Backup) {
		t.Errorf("%+v", res)
	}
	if !strings.Contains(res.Restore, "-w") || !strings.Contains(res.Restore, res.Backup) {
		t.Errorf("restore command %q", res.Restore)
	}
	st := r.f.state()
	if st.Units[1].Serial != "ADSB0001" || st.Units[1].Product != "SAT_BEACON" || st.Units[0].Serial != "00000001" {
		t.Errorf("the write touched more than the serial of unit 1: %+v", st.Units)
	}
	if len(st.Forbidden) != 0 {
		t.Errorf("forbidden options used: %v", st.Forbidden)
	}
	// order: check read, backup dump, write, read back
	var kinds []string
	for _, c := range st.Calls {
		switch {
		case slices.Contains(c, "-s"):
			kinds = append(kinds, "write")
		case slices.Contains(c, "-r"):
			kinds = append(kinds, "read")
		}
	}
	if !slices.Equal(kinds, []string{"read", "read", "write", "read"}) {
		t.Errorf("sequence %v", kinds)
	}
	if p := r.svc.Pending(); len(p) != 1 || p[0].Old != "00000020" || p[0].New != "ADSB0001" {
		t.Errorf("pending %+v", p)
	}
	if len(r.renamed) != 0 {
		t.Error("the configuration must not move before the dongle shows the new serial")
	}
}

func TestApply_ManufacturerAndProductOnly(t *testing.T) {
	r := two(t)
	res, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(0), Manufacturer: "FD Labs", Product: "ADS-B 1090", Confirm: "00000001"})
	if err != nil {
		t.Fatal(err)
	}
	st := r.f.state()
	if st.Units[0].Manufacturer != "FD Labs" || st.Units[0].Product != "ADS-B 1090" || st.Units[0].Serial != "00000001" {
		t.Errorf("%+v", st.Units[0])
	}
	if res.Replug != true || len(r.svc.Pending()) != 0 {
		t.Errorf("a serial that did not change leaves nothing pending: %+v", r.svc.Pending())
	}
}

func TestApply_NeedsTheTypedConfirmation(t *testing.T) {
	r := two(t)
	for _, c := range []string{"", "adsb0001", "00000020", "yes"} {
		_, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ADSB0001", Confirm: c})
		if !errors.Is(err, ErrConfirm) {
			t.Errorf("confirm %q: %v", c, err)
		}
	}
	if r.f.state().Units[1].Serial != "00000020" {
		t.Error("nothing may be written without the confirmation")
	}
}

func TestApply_TicketIsSingleUseAndExpires(t *testing.T) {
	r := two(t)
	tok := r.ticket(1)
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: tok, Serial: "ADSB0001", Confirm: "ADSB0001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: tok, Serial: "ADSB0002", Confirm: "ADSB0002"}); !errors.Is(err, ErrBadToken) {
		t.Errorf("reuse: %v", err)
	}
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: "nope", Serial: "ADSB0002", Confirm: "ADSB0002"}); !errors.Is(err, ErrBadToken) {
		t.Errorf("unknown: %v", err)
	}
	tok = r.ticket(0)
	r.now = r.now.Add(TokenTTL + time.Second)
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: tok, Serial: "ADSB0003", Confirm: "ADSB0003"}); !errors.Is(err, ErrBadToken) {
		t.Errorf("expired: %v", err)
	}
}

func TestApply_RefusesASerialAnotherDongleHas(t *testing.T) {
	r := two(t)
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "00000001", Confirm: "00000001"}); !errors.Is(err, ErrSerialUsed) {
		t.Errorf("same serial: %v", err)
	}
	r.units[0].Serial = "abcd0001"
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ABCD0001", Confirm: "ABCD0001"}); !errors.Is(err, ErrSerialUsed) {
		t.Errorf("serials differing only in case are the same: %v", err)
	}
}

func TestApply_RefusesBadValuesAndNoChange(t *testing.T) {
	r := two(t)
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "bad serial", Confirm: "bad serial"}); !errors.Is(err, ErrBadSerial) {
		t.Errorf("serial: %v", err)
	}
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Manufacturer: "x;y", Confirm: "00000020"}); !errors.Is(err, ErrBadText) {
		t.Errorf("text: %v", err)
	}
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "00000020", Confirm: "00000020"}); !errors.Is(err, ErrNoChange) {
		t.Errorf("same values: %v", err)
	}
}

func TestApply_RechecksThatTheDongleIsStillFree(t *testing.T) {
	r := two(t)
	tok := r.ticket(1)
	r.units[1].Owner = "datalink" // taken between the check and the write
	_, err := r.svc.Apply(context.Background(), ApplyRequest{Token: tok, Serial: "ADSB0001", Confirm: "ADSB0001"})
	var be *BusyError
	if !errors.As(err, &be) {
		t.Fatalf("err %v", err)
	}
	if r.f.state().Units[1].Serial != "00000020" {
		t.Error("written although busy")
	}
}

func TestApply_WriteFailureKeepsTheBackupAndSaysHowToRestore(t *testing.T) {
	r := two(t)
	r.f.update(func(s *fakeState) { s.FailWrite = true })
	res, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ADSB0001", Confirm: "ADSB0001"})
	if err == nil || !strings.Contains(err.Error(), "backup kept in") || !fileHasData(res.Backup) {
		t.Fatalf("%v %+v", err, res)
	}
	if len(r.svc.Pending()) != 0 {
		t.Error("a failed write is not pending")
	}
}

func TestApply_ReadBackMismatchIsAnError(t *testing.T) {
	r := two(t)
	r.f.update(func(s *fakeState) { s.Garble = true })
	_, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ADSB0001", Confirm: "ADSB0001"})
	if err == nil || !strings.Contains(err.Error(), "reads back") || !strings.Contains(err.Error(), "-w") {
		t.Errorf("err %v", err)
	}
}

func TestVerify_FollowsTheConfigurationOnlyWhenTheDongleShowsTheNewSerial(t *testing.T) {
	r := two(t)
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ADSB0001", Confirm: "ADSB0001"}); err != nil {
		t.Fatal(err)
	}
	// not replugged yet: the list still has the old serial
	res, err := r.svc.Verify(context.Background(), VerifyRequest{Serial: "ADSB0001"})
	if err != nil || res.Found || len(r.renamed) != 0 || r.rescans != 1 {
		t.Fatalf("%+v %v renamed=%v", res, err, r.renamed)
	}
	r.units[1].Serial = "ADSB0001" // replugged
	res, err = r.svc.Verify(context.Background(), VerifyRequest{Serial: "ADSB0001"})
	if err != nil || !res.Found || res.Index != 1 || len(res.Updated) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if len(r.renamed) != 1 || r.renamed[0] != [2]string{"00000020", "ADSB0001"} {
		t.Errorf("renamed %v", r.renamed)
	}
	if len(r.svc.Pending()) != 0 {
		t.Error("done renames leave the pending list")
	}
	if _, err := r.svc.Verify(context.Background(), VerifyRequest{Serial: "ADSB0001"}); err != nil || len(r.renamed) != 1 {
		t.Error("a second verify must not rename again")
	}
}

func TestPending_SurvivesARestartAndReconcileFollowsIt(t *testing.T) {
	r := two(t)
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ADSB0001", Confirm: "ADSB0001"}); err != nil {
		t.Fatal(err)
	}
	again := &Service{Tool: r.svc.Tool, Dir: r.svc.Dir, Units: r.svc.Units, OnRenamed: r.svc.OnRenamed}
	if p := again.Pending(); len(p) != 1 || p[0].New != "ADSB0001" {
		t.Fatalf("pending after restart %+v", p)
	}
	r.units[1].Serial = "ADSB0001"
	if got := again.Reconcile(); len(got) != 1 || len(r.renamed) != 1 {
		t.Errorf("reconcile %v renamed %v", got, r.renamed)
	}
}

func TestVerify_OldSerialStillPresentDoesNotRewriteTheConfiguration(t *testing.T) {
	// two identical dongles (the case that needs the rename): the configuration named "00000001" ambiguously
	r := newRig(t, fakeUnit{"Realtek", "A", "00000001", false}, fakeUnit{"Realtek", "A", "00000001", false})
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ADSB0001", Confirm: "ADSB0001"}); err != nil {
		t.Fatal(err)
	}
	r.units[1].Serial = "ADSB0001"
	res, _ := r.svc.Verify(context.Background(), VerifyRequest{Serial: "ADSB0001"})
	if !res.Found || !res.OldPresent || len(r.renamed) != 0 {
		t.Errorf("%+v renamed %v", res, r.renamed)
	}
}

func TestApply_DuplicateSerialsAreWrittenByIndex(t *testing.T) {
	r := newRig(t, fakeUnit{"Realtek", "A", "00000001", false}, fakeUnit{"Realtek", "A", "00000001", false})
	r.units[0].Duplicate, r.units[1].Duplicate = true, true
	if _, err := r.svc.Apply(context.Background(), ApplyRequest{Token: r.ticket(1), Serial: "ADSB0001", Confirm: "ADSB0001"}); err != nil {
		t.Fatal(err)
	}
	st := r.f.state()
	if st.Units[0].Serial != "00000001" || st.Units[1].Serial != "ADSB0001" {
		t.Errorf("%+v", st.Units)
	}
}

func TestBackupName(t *testing.T) {
	got := BackupName(time.Date(2026, 12, 22, 1, 2, 3, 0, time.UTC), "00000020", 1)
	if got != "eeprom-20261222-010203-00000020-dev1.bin" {
		t.Error(got)
	}
	if !strings.Contains(BackupName(time.Now(), "", 0), "noserial") {
		t.Error("no serial")
	}
	_ = os.Remove
}

func TestUnitsOf(t *testing.T) {
	entries := []device.Entry{
		{Key: "rtlsdr:A", Info: driver.Info{Driver: "rtlsdr", Serial: "A", Name: "Realtek X"}, Index: 0, State: device.Detected},
		{Key: "rtlsdr:B", Info: driver.Info{Driver: "rtlsdr", Serial: "B"}, Index: 1, State: device.Running, Owner: "airband"},
		{Key: "rtlsdr:C", Info: driver.Info{Driver: "rtlsdr", Serial: "C"}, Index: 2, State: device.Busy, Owner: "dump1090", External: true},
		{Key: "rtlsdr:D", Info: driver.Info{Driver: "rtlsdr", Serial: "D"}, Index: 3, State: device.Busy},
		{Key: "rtlsdr:E", Info: driver.Info{Driver: "rtlsdr", Serial: "E"}, Index: 4, State: device.Running, Owner: "airband", Duplicate: true},
		{Key: "airspy:Z", Info: driver.Info{Driver: "airspy", Serial: "Z"}, Index: 0},
		// unplugged: after a rename the old serial once counted as a second dongle
		{Key: "rtlsdr:F", Info: driver.Info{Driver: "rtlsdr", Serial: "F"}, Index: 0, State: device.Lost},
	}
	got := UnitsOf(entries, "airband")
	if len(got) != 5 {
		t.Fatalf("only plugged-in RTL-SDR units: %+v", got)
	}
	if got[0].Owner != "" || got[0].Ours {
		t.Errorf("free: %+v", got[0])
	}
	if !got[1].Ours || got[1].Owner != "airband" {
		t.Errorf("our module: %+v", got[1])
	}
	if got[2].Ours || !got[2].External {
		t.Errorf("external program: %+v", got[2])
	}
	if got[3].Owner == "" {
		t.Errorf("busy without an owner is still held: %+v", got[3])
	}
	if got[4].Ours {
		t.Errorf("a duplicate serial is never released by serial: %+v", got[4])
	}
}

// Some receivers have no EEPROM: nothing can be written, and the person has to be told that instead of "failed".
func TestCheck_ADongleWithoutEEPROMSaysSo(t *testing.T) {
	r := two(t)
	r.f.update(func(s *fakeState) { s.NoEEPROM = []int{1} })
	res, err := r.svc.Check(context.Background(), CheckRequest{Index: 1, Serial: "00000020"})
	if !errors.Is(err, ErrNoEEPROM) || res.Free || res.Token != "" {
		t.Fatalf("%+v %v", res, err)
	}
	code, m := post(t, r.svc.Handler(), "/check", `{"index":1,"serial":"00000020"}`)
	if code != 422 || m["error"] != "no_eeprom" {
		t.Errorf("%d %v", code, m)
	}
}
