// Package diag explains why a computer does not see its SDR dongles. It looks at what a user can get wrong, in the
// order it goes wrong: the program itself (32 or 64 bit), the vendor library (is the file there, is it the right
// architecture, does it load), the USB driver Windows or Linux bound to the dongle (WinUSB, the DVB-T television
// driver, the access rule), and finally what each driver lists. It only reads: it never installs, changes or opens a
// dongle for streaming, so it is safe to run while another program holds the receiver.
//
// The operating system is reached through System, so every scenario is tested with a simulated computer.
package diag

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/airspy"
	"github.com/jmceara/fd-sdr/driver/airspyhf"
	"github.com/jmceara/fd-sdr/driver/native"
	"github.com/jmceara/fd-sdr/driver/rtlsdr"
	"github.com/jmceara/fd-sdr/driver/soapy"
)

// ZadigURL is where the WinUSB driver installer is published.
const ZadigURL = "https://zadig.akeo.ie/"

// Level is how serious an Item is.
type Level string

// The levels of an Item.
const (
	OK   Level = "ok"
	Info Level = "info"
	Warn Level = "warn"
	Fail Level = "fail"
)

// Item is one finding.
type Item struct {
	Level  Level    `json:"level"`
	Driver string   `json:"driver,omitempty"`
	Title  string   `json:"title"`
	Detail []string `json:"detail,omitempty"` // facts behind the title
	Fix    []string `json:"fix,omitempty"`    // what to do, in order
}

// Device is one dongle a driver lists.
type Device struct {
	Driver string `json:"driver"`
	ID     string `json:"id"`
	Serial string `json:"serial,omitempty"`
	Name   string `json:"name"`
}

// Report is the result of Run.
type Report struct {
	OS      string   `json:"os"`
	Arch    string   `json:"arch"`
	Items   []Item   `json:"items"`
	Devices []Device `json:"devices"`
}

// Failed reports whether something stops a wanted dongle from working.
func (r Report) Failed() bool {
	for _, it := range r.Items {
		if it.Level == Fail {
			return true
		}
	}
	return false
}

// Probe describes one driver for the diagnostics.
type Probe struct {
	Name  string   // "rtlsdr"
	Label string   // "RTL-SDR"
	USB   []string // "vid:pid" of the units that driver reads; empty for a driver with no fixed USB identity
	Spec  native.Spec
	List  func(lib string) ([]driver.Info, error)
}

// Probes returns the drivers of this library.
func Probes() []Probe {
	return []Probe{
		{Name: "rtlsdr", Label: "RTL-SDR", USB: []string{"0bda:2838", "0bda:2832"}, Spec: rtlsdr.LibSpec(), List: rtlsdr.List},
		{Name: "airspy", Label: "Airspy", USB: []string{"1d50:60a1"}, Spec: airspy.LibSpec(), List: airspy.List},
		{Name: "airspyhf", Label: "Airspy HF+", USB: []string{"03eb:800c"}, Spec: airspyhf.LibSpec(), List: airspyhf.List},
		{Name: "soapy", Label: "SoapySDR", Spec: soapy.LibSpec(), List: soapy.List},
	}
}

// Options configure Run.
type Options struct {
	Probes []Probe // default: Probes()
	// Want names the drivers the user expects to work: a missing library is a failure for them, only a note for the
	// others. Default: rtlsdr. A driver whose dongle is plugged in or listed is wanted too.
	Want []string
	// Lib overrides the library file or folder, as the programs' -lib does.
	Lib string
	// Verbose adds every place tried for a library and the environment.
	Verbose bool
	System  System
}

// Run collects the report.
func Run(ctx context.Context, o Options) Report {
	if o.Probes == nil {
		o.Probes = Probes()
	}
	if o.Want == nil {
		o.Want = []string{"rtlsdr"}
	}
	s := o.System.withDefaults()
	r := Report{OS: s.OS, Arch: s.Arch}
	add := func(it Item) { r.Items = append(r.Items, it) }

	if is32(s.Arch) {
		add(Item{Level: Fail, Title: "this program is " + s.Arch + " (32-bit)",
			Detail: []string{"the SDR libraries are loaded at run time and must match the program: only 64-bit builds work"},
			Fix:    []string{"download the 64-bit build of the program (amd64 or arm64)"}})
	}

	var ids []string
	for _, p := range o.Probes {
		ids = append(ids, p.USB...)
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	nodes, nerr := s.usbNodes(cctx, ids)
	if nerr != nil {
		add(Item{Level: Info, Title: "the USB devices could not be listed", Detail: []string{nerr.Error()}})
	}

	for _, p := range o.Probes {
		probeOne(&r, s, o, p, nodes, nerr == nil)
	}
	if nerr == nil && len(nodes) == 0 {
		add(Item{Level: Info, Title: "no USB device of a known SDR family is plugged in",
			Fix: []string{"plug the dongle in directly (not through an unpowered hub), try another USB port, and check it is lit"}})
	}
	if o.Verbose {
		add(Item{Level: Info, Title: "environment", Detail: s.environment()})
	}
	return r
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func probeOne(r *Report, s System, o Options, p Probe, all []USBNode, haveUSB bool) {
	var mine []USBNode
	for _, n := range all {
		if contains(p.USB, n.VIDPID) {
			mine = append(mine, n)
		}
	}
	title := func(t string) string { return p.Label + ": " + t }
	add := func(it Item) {
		it.Driver = p.Name
		r.Items = append(r.Items, it)
	}

	infos, err := p.List(o.Lib)
	wanted := contains(o.Want, p.Name) || len(mine) > 0 || len(infos) > 0

	// 1. the library
	places := tried(s, p.Spec, o.Lib)
	libOK := err == nil || !errorsIsUnavailable(err)
	switch {
	case libOK:
		it := Item{Level: OK, Title: title("library loaded")}
		if o.Verbose {
			it.Detail = places.lines()
		}
		add(it)
	case !wanted:
		it := Item{Level: Info, Title: title("library not installed (not needed: no such dongle is plugged in or asked for)")}
		if o.Verbose {
			it.Detail = places.lines()
		}
		add(it)
		return
	default:
		it := Item{Level: Fail, Title: title("library not found or not loadable"), Detail: places.lines()}
		it.Detail = append([]string{err.Error()}, it.Detail...)
		it.Fix = libraryFix(s, p, places)
		add(it)
	}

	// 2. the USB driver of each unit plugged in
	if haveUSB {
		driverItems(s, p, mine, add)
	}

	// 3. what the library lists
	if !libOK {
		return
	}
	if err != nil {
		add(Item{Level: Fail, Title: title("the library could not list the dongles"), Detail: []string{err.Error()}})
		return
	}
	held := 0
	for _, inf := range infos {
		r.Devices = append(r.Devices, Device{Driver: p.Name, ID: inf.ID, Serial: inf.Serial, Name: inf.Name})
		if strings.HasPrefix(inf.Name, "Unidentified") {
			held++
		}
	}
	switch {
	case len(infos) > 0 && held == 0:
		add(Item{Level: OK, Title: title(fmt.Sprintf("%d dongle(s) listed", len(infos)))})
	case held > 0:
		add(Item{Level: Warn, Title: title(fmt.Sprintf("%d dongle(s) present but not readable", held)),
			Detail: []string{"the library sees the unit but cannot read its identity: another program holds it, or there is no permission"},
			Fix:    busyFix(s)})
	case len(mine) > 0:
		add(Item{Level: Fail, Title: title("a dongle is plugged in but the library lists none"),
			Detail: []string{"the USB driver looks right, yet the library found no unit"},
			Fix: []string{"unplug the dongle, wait five seconds and plug it into another USB port (a USB 2.0 port is fine)",
				"close every other program that can use it (SDR#, SDR++, rtl_tcp, another copy of this program)",
				"if it still fails, run again with -v and keep the report"}})
	case wanted && haveUSB:
		add(Item{Level: Info, Title: title("no dongle listed")})
	}
}

func driverItems(s System, p Probe, mine []USBNode, add func(Item)) {
	if len(mine) == 0 {
		return
	}
	switch s.OS {
	case "windows":
		bad := winUSBProblems(mine)
		for _, n := range radioNodes(mine) { // a problem code on interface 1 or the parent does not stop the radio
			if n.Problem != 0 {
				add(Item{Level: Fail, Title: p.Label + ": Windows reports a driver problem (code " + fmt.Sprint(n.Problem) + ")",
					Detail: []string{n.ID}, Fix: zadigSteps()})
			}
		}
		if len(bad) > 0 {
			var d []string
			for _, n := range bad {
				d = append(d, fmt.Sprintf("%s uses the driver %q", n.ID, orNone(n.Service)))
			}
			add(Item{Level: Fail, Title: p.Label + ": plugged in without the WinUSB driver", Detail: d, Fix: zadigSteps()})
			return
		}
		add(Item{Level: OK, Title: p.Label + ": the dongle uses the WinUSB driver"})
	case "linux":
		for _, n := range mine {
			if strings.HasPrefix(n.Service, "dvb_usb") || strings.HasPrefix(n.Service, "rtl28") {
				add(Item{Level: Fail, Title: p.Label + ": the Linux television (DVB-T) driver holds the dongle",
					Detail: []string{n.ID + " is bound to " + n.Service},
					Fix: []string{"echo 'blacklist dvb_usb_rtl28xxu' | sudo tee /etc/modprobe.d/blacklist-rtl.conf",
						"sudo rmmod dvb_usb_rtl28xxu rtl2832 rtl2830   (or restart), then plug the dongle in again"}})
				return
			}
		}
		if !anyExists(s, udevRules) {
			add(Item{Level: Warn, Title: p.Label + ": no USB access rule found", Detail: []string{"without one only root can open the dongle"},
				Fix: []string{"install the library's udev rules (Debian/Ubuntu: sudo apt install rtl-sdr), or the host program's setup",
					"then unplug and plug the dongle again, and make sure your user is in the plugdev group"}})
			return
		}
		add(Item{Level: OK, Title: p.Label + ": the dongle is not claimed by a television driver and an access rule exists"})
	}
}

var udevRules = []string{
	"/etc/udev/rules.d/60-fd-rtlsdr.rules", "/etc/udev/rules.d/rtl-sdr.rules", "/etc/udev/rules.d/20-rtlsdr.rules",
	"/lib/udev/rules.d/60-librtlsdr.rules", "/usr/lib/udev/rules.d/60-librtlsdr.rules", "/lib/udev/rules.d/rtl-sdr.rules",
	"/etc/udev/rules.d/60-fd-airspyhf.rules", "/lib/udev/rules.d/52-airspy.rules", "/etc/udev/rules.d/52-airspy.rules",
}

func anyExists(s System, paths []string) bool {
	for _, p := range paths {
		if s.Exists(p) {
			return true
		}
	}
	return false
}

func zadigSteps() []string {
	return []string{
		"1. download Zadig (" + ZadigURL + ") and run it as administrator",
		"2. Options > List All Devices",
		"3. pick the dongle: 'Bulk-In, Interface (Interface 0)' for an RTL-SDR (its USB ID must read 0BDA 2838)",
		"4. choose WinUSB in the right-hand box and press Replace Driver (or Install Driver)",
		"5. unplug the dongle and plug it in again, then run this check again",
		"Do not replace the driver of 'Interface 1' or of the composite parent: only Interface 0 carries the radio.",
	}
}

func busyFix(s System) []string {
	if s.OS == "windows" {
		return []string{"close SDR#, SDR++, rtl_tcp and any other copy of this program, then plug the dongle in again",
			"if the dongle still shows as unidentified, its driver is not WinUSB: follow the Zadig steps above"}
	}
	return []string{"close every other program that uses the dongle",
		"on Linux check the access rule and your group (plugdev), then plug the dongle in again"}
}

func is32(arch string) bool { return arch == "386" || arch == "arm" }

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// libraryFix says what to do about a library that did not load, from what the search found.
func libraryFix(s System, p Probe, t triedPlaces) []string {
	var fix []string
	for _, f := range t.found {
		if f.arch != "" && f.arch != s.Arch {
			fix = append(fix, fmt.Sprintf("%s is %s but this program is %s: replace it with the %s build of the library", f.path, f.arch, s.Arch, s.Arch))
		}
	}
	if len(fix) == 0 && len(t.found) > 0 {
		fix = append(fix, "the file is there but did not load: a library it depends on is probably missing next to it (on Windows rtlsdr.dll needs libusb-1.0.dll and the Visual C++ runtime); put the whole release folder, not only the one file")
	}
	if len(fix) == 0 {
		fix = append(fix, p.Spec.Hint)
	}
	return fix
}

func errorsIsUnavailable(err error) bool { return errors.Is(err, driver.ErrUnavailable) }

type foundFile struct{ path, arch string }

type triedPlaces struct {
	found   []foundFile // files that exist among the places tried
	missing []string
	bare    []string
}

func (t triedPlaces) lines() []string {
	var out []string
	for _, f := range t.found {
		a := f.arch
		if a == "" {
			a = "architecture unknown"
		}
		out = append(out, "found: "+f.path+" ("+a+")")
	}
	for _, m := range t.missing {
		out = append(out, "not there: "+m)
	}
	for _, b := range t.bare {
		out = append(out, "system search for: "+b)
	}
	return out
}

func tried(s System, spec native.Spec, override string) triedPlaces {
	var t triedPlaces
	for _, c := range native.Candidates(spec, override) {
		switch {
		case c.Bare:
			t.bare = append(t.bare, c.Path)
		case s.Exists(c.Path):
			a, _ := s.FileArch(c.Path)
			t.found = append(t.found, foundFile{c.Path, a})
		default:
			t.missing = append(t.missing, c.Path)
		}
	}
	return t
}
