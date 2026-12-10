package diag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/native"
)

func rtlProbe(list func(string) ([]driver.Info, error)) Probe {
	return Probe{Name: "rtlsdr", Label: "RTL-SDR", USB: []string{"0bda:2838", "0bda:2832"},
		Spec: native.Spec{Name: "librtlsdr", Files: native.Names{Windows: []string{"rtlsdr.dll"}, Linux: []string{"librtlsdr.so.0"}}, Hint: "install the library"},
		List: list}
}

func found(infos ...driver.Info) func(string) ([]driver.Info, error) {
	return func(string) ([]driver.Info, error) { return infos, nil }
}

func missing(string) ([]driver.Info, error) {
	return nil, driver.Unavailable("librtlsdr not found; tried rtlsdr.dll (not found)")
}

func windows(psOut string) System {
	return System{OS: "windows", Arch: "amd64", Getenv: func(string) string { return "" },
		Exists: func(string) bool { return false }, FileArch: func(string) (string, error) { return "", nil },
		Run: func(context.Context, string, ...string) (string, error) { return psOut, nil }}
}

func run(t *testing.T, s System, p Probe) Report {
	t.Helper()
	return Run(context.Background(), Options{Probes: []Probe{p}, System: s})
}

// has returns the first item whose title contains sub, or fails.
func has(t *testing.T, r Report, level Level, sub string) Item {
	t.Helper()
	for _, it := range r.Items {
		if it.Level == level && strings.Contains(it.Title, sub) {
			return it
		}
	}
	var b bytes.Buffer
	r.WriteText(&b)
	t.Fatalf("no %s item containing %q in:\n%s", level, sub, b.String())
	return Item{}
}

const dongle = `USB\VID_0BDA&PID_2838\00000001`

func TestWindows_DongleWithoutWinUSB(t *testing.T) {
	r := run(t, windows(dongle+"|RTL2832UUSB|0\n"), rtlProbe(found()))
	it := has(t, r, Fail, "without the WinUSB driver")
	if !strings.Contains(strings.Join(it.Fix, " "), "Zadig") || !strings.Contains(strings.Join(it.Detail, " "), "RTL2832UUSB") {
		t.Fatalf("%+v", it)
	}
	if !r.Failed() {
		t.Fatal("must fail")
	}
}

func TestWindows_WinUSBOnlyOnTheParentNode(t *testing.T) {
	// composite dongle: parent usbccgp (fine), interface 0 still on another driver
	out := dongle + "|usbccgp|0\nUSB\\VID_0BDA&PID_2838&MI_00\\1|RTL2832UUSB|0\n"
	has(t, run(t, windows(out), rtlProbe(found())), Fail, "without the WinUSB driver")
}

func TestWindows_WinUSBOnInterfaceZeroIsFine(t *testing.T) {
	out := dongle + "|usbccgp|0\nUSB\\VID_0BDA&PID_2838&MI_00\\1|WinUSB|0\n"
	r := run(t, windows(out), rtlProbe(found(driver.Info{Driver: "rtlsdr", ID: "rtl-1", Serial: "00000001", Name: "RTLSDRBlog Blog V4"})))
	has(t, r, OK, "uses the WinUSB driver")
	has(t, r, OK, "1 dongle(s) listed")
	if r.Failed() || len(r.Devices) != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestWindows_DriverProblemCode(t *testing.T) {
	has(t, run(t, windows(dongle+"|WinUSB|10\n"), rtlProbe(found())), Fail, "driver problem (code 10)")
}

// TestWindows_ProblemCodeOnInterfaceOneIsIgnored_Regression2026: interface 1 of an RTL-SDR never carries the radio and
// has no driver (code 28) on a healthy computer; only interface 0 and a dongle that is a single node count.
func TestWindows_ProblemCodeOnInterfaceOneIsIgnored_Regression2026(t *testing.T) {
	out := `USB\VID_0BDA&PID_2838\00000001|usbccgp|0` + "\n" +
		`USB\VID_0BDA&PID_2838&MI_00\1|WinUSB|0` + "\n" +
		`USB\VID_0BDA&PID_2838&MI_01\1||28` + "\n"
	r := run(t, windows(out), rtlProbe(found(driver.Info{Driver: "rtlsdr", ID: "rtl-1", Serial: "00000001", Name: "RTL2838UHIDIR"})))
	has(t, r, OK, "uses the WinUSB driver")
	if r.Failed() {
		t.Fatalf("a healthy dongle must not fail: %+v", r.Items)
	}
	// the same code on interface 0 is a real problem
	bad := `USB\VID_0BDA&PID_2838&MI_00\1|WinUSB|28` + "\n"
	has(t, run(t, windows(bad), rtlProbe(found())), Fail, "driver problem (code 28)")
}

func TestLibraryMissingIsFailForTheWantedDriverOnly(t *testing.T) {
	r := Run(context.Background(), Options{System: windows(""),
		Probes: []Probe{rtlProbe(missing), {Name: "airspy", Label: "Airspy", USB: []string{"1d50:60a1"}, Spec: native.Spec{Name: "libairspy"}, List: missing}}})
	has(t, r, Fail, "RTL-SDR: library not found")
	has(t, r, Info, "Airspy: library not installed")
	has(t, r, Info, "no USB device of a known SDR family")
}

func TestLibraryMissingButDonglePluggedIsFailForThatDriver(t *testing.T) {
	r := Run(context.Background(), Options{System: windows(`USB\VID_1D50&PID_60A1\1|WinUSB|0`),
		Probes: []Probe{{Name: "airspy", Label: "Airspy", USB: []string{"1d50:60a1"}, Spec: native.Spec{Name: "libairspy", Hint: "get airspy.dll"}, List: missing}}})
	it := has(t, r, Fail, "Airspy: library not found")
	if !strings.Contains(strings.Join(it.Fix, " "), "get airspy.dll") {
		t.Fatalf("%+v", it)
	}
}

func TestLibrary32BitIsNamed(t *testing.T) {
	s := windows("")
	s.Exists = func(p string) bool { return strings.Contains(p, "rtlsdr") && strings.Contains(p, "native") }
	s.FileArch = func(string) (string, error) { return "386", nil }
	r := run(t, s, rtlProbe(missing))
	it := has(t, r, Fail, "library not found")
	if !strings.Contains(strings.Join(it.Fix, " "), "is 386 but this program is amd64") {
		t.Fatalf("%+v", it)
	}
}

func TestProgram32BitFails(t *testing.T) {
	s := windows("")
	s.Arch = "386"
	has(t, run(t, s, rtlProbe(found())), Fail, "32-bit")
}

func TestHeldByAnotherProgram(t *testing.T) {
	out := dongle + "|WinUSB|0\n"
	r := run(t, windows(out), rtlProbe(found(driver.Info{Driver: "rtlsdr", ID: "rtl-idx0", Name: "Unidentified RTL2832U (in use by another program or no permission)"})))
	has(t, r, Warn, "present but not readable")
	if r.Failed() {
		t.Fatal("a held dongle is a warning, not a failure")
	}
}

func TestDriverOkButNothingListed(t *testing.T) {
	has(t, run(t, windows(dongle+"|WinUSB|0\n"), rtlProbe(found())), Fail, "plugged in but the library lists none")
}

func TestNothingPluggedIn(t *testing.T) {
	r := run(t, windows(""), rtlProbe(found()))
	has(t, r, Info, "no USB device of a known SDR family")
	if r.Failed() {
		t.Fatal("an empty USB bus is not a software failure")
	}
	var b bytes.Buffer
	r.WriteText(&b)
	if !strings.Contains(b.String(), "no dongle was found") {
		t.Fatal(b.String())
	}
}

func TestUSBListingFailureIsOnlyANote(t *testing.T) {
	s := windows("")
	s.Run = func(context.Context, string, ...string) (string, error) {
		return "", errors.New("powershell not found")
	}
	r := run(t, s, rtlProbe(found(driver.Info{Driver: "rtlsdr", ID: "rtl-1", Name: "x"})))
	has(t, r, Info, "USB devices could not be listed")
	has(t, r, OK, "dongle(s) listed")
}

// fakeSysfs builds a Linux /sys/bus/usb/devices with one dongle bound to boundDriver.
func fakeSysfs(boundDriver string, rules bool) System {
	files := map[string]string{
		sysUSB + "/1-2/idVendor": "0bda\n", sysUSB + "/1-2/idProduct": "2838\n",
		sysUSB + "/1-1/idVendor": "8087\n", sysUSB + "/1-1/idProduct": "0024\n",
	}
	return System{OS: "linux", Arch: "amd64", Getenv: func(string) string { return "" },
		Exists:   func(p string) bool { return rules && strings.HasSuffix(p, "rtl-sdr.rules") },
		FileArch: func(string) (string, error) { return "amd64", nil },
		ReadDir:  func(string) ([]string, error) { return []string{"1-1", "1-2", "1-2:1.0", "usb1"}, nil },
		ReadFile: func(p string) ([]byte, error) {
			if v, ok := files[p]; ok {
				return []byte(v), nil
			}
			return nil, errors.New("absent")
		},
		Readlink: func(p string) (string, error) {
			if p == sysUSB+"/1-2:1.0/driver" && boundDriver != "" {
				return "../../../../bus/usb/drivers/" + boundDriver, nil
			}
			return "", errors.New("no link")
		}}
}

func TestLinux_DVBTDriverHoldsTheDongle(t *testing.T) {
	it := has(t, run(t, fakeSysfs("dvb_usb_rtl28xxu", true), rtlProbe(found())), Fail, "television (DVB-T) driver")
	if !strings.Contains(strings.Join(it.Fix, " "), "blacklist") {
		t.Fatalf("%+v", it)
	}
}

func TestLinux_NoAccessRule(t *testing.T) {
	has(t, run(t, fakeSysfs("", false), rtlProbe(found())), Warn, "no USB access rule")
}

func TestLinux_ReadyDongle(t *testing.T) {
	r := run(t, fakeSysfs("", true), rtlProbe(found(driver.Info{Driver: "rtlsdr", ID: "rtl-1", Serial: "1", Name: "RTL2832U"})))
	has(t, r, OK, "not claimed by a television driver")
	has(t, r, OK, "1 dongle(s) listed")
	if r.Failed() {
		t.Fatal("ready")
	}
}

func TestParseWindowsNodes(t *testing.T) {
	n := parseWindowsNodes("junk\n"+`usb\vid_0bda&pid_2838&mi_00\a|WinUSB|0`+"\r\n"+`USB\VID_DEAD&PID_BEEF\x|WinUSB|0`+"\n", []string{"0bda:2838"})
	if len(n) != 1 || n[0].Service != "WinUSB" || !strings.Contains(n[0].ID, "&MI_00") || n[0].VIDPID != "0bda:2838" {
		t.Fatalf("%+v", n)
	}
}

func TestReportJSONAndText(t *testing.T) {
	r := run(t, windows(dongle+"|RTL2832UUSB|0\n"), rtlProbe(found()))
	var b bytes.Buffer
	if err := r.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(b.Bytes(), &back); err != nil || len(back.Items) != len(r.Items) || back.OS != "windows" {
		t.Fatalf("%v %s", err, b.String())
	}
	b.Reset()
	r.WriteText(&b)
	for _, want := range []string{"[FAIL]", "WinUSB", "Zadig", "Nothing was installed or changed"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("text lacks %q", want)
		}
	}
}

func TestVerboseListsPlacesTried(t *testing.T) {
	s := windows("")
	r := Run(context.Background(), Options{Probes: []Probe{rtlProbe(missing)}, System: s, Verbose: true})
	it := has(t, r, Fail, "library not found")
	if !strings.Contains(strings.Join(it.Detail, "\n"), "rtlsdr") {
		t.Fatalf("%+v", it)
	}
}
