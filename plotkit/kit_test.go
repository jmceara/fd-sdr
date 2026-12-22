package plotkit

import (
	"encoding/json"
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

func kitFiles(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := fs.WalkDir(embedded, "assets", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := embedded.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The kit is shared by unrelated applications: nothing of a product may be in it.
func TestKitHasNoProductWords(t *testing.T) {
	words := regexp.MustCompile(`(?i)air` + `band|data` + `link|ac` + `ars|\bvoice\b|log ?in\b|pass` + `word|signed ?in|\bsign ?out\b`)
	for p, s := range kitFiles(t) {
		for i, line := range strings.Split(s, "\n") {
			if m := words.FindString(line); m != "" {
				t.Errorf("%s:%d mentions %q", p, i+1, m)
			}
		}
	}
}

func TestKitFiles_UTF8NoBOMAndLF(t *testing.T) {
	for p, s := range kitFiles(t) {
		if strings.HasPrefix(s, "\xef\xbb\xbf") || strings.Contains(s, "\r") {
			t.Errorf("%s has a BOM or CR line endings", p)
		}
	}
}

func TestKitLocalesHaveTheSameKeys(t *testing.T) {
	keys := func(lang string) []string {
		m, err := Translations(lang)
		if err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		var k []string
		for n := range m {
			k = append(k, n)
		}
		sort.Strings(k)
		return k
	}
	en := keys("en")
	for _, lang := range Locales[1:] {
		if !slices.Equal(en, keys(lang)) {
			t.Errorf("%s and en have different keys", lang)
		}
	}
}

// namesScript loads the kit in a stub page and prints the public names it defines.
const namesScript = `
const fs = require("fs"), path = require("path"), vm = require("vm");
const win = { AB: { lsGet: () => null, lsSet() {}, t: k => k }, document: { readyState: "complete", getElementById: () => null, addEventListener() {} } };
win.window = win;
vm.createContext(win);
for (const f of process.argv.slice(2)) vm.runInContext(fs.readFileSync(f, "utf8"), win);
const names = [];
for (const n of ["appstyle", "spectrum", "waterfall", "levels", "period", "setshell", "identity"]) for (const k of Object.keys(win.AB[n])) names.push(n + "." + k);
for (const n of ["PlotView", "viewWindow", "zoomWindow"]) if (win.AB[n]) names.push(n);
console.log(JSON.stringify(names));
`

// The names the host pages call: removing one breaks every application that uses the kit.
func TestKitExportsWhatHostsCall(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH; the runtime check needs it")
	}
	script := filepath.Join(testtmp.Dir(t), "names.js")
	if err := os.WriteFile(script, []byte(namesScript), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{script}
	for _, s := range Scripts {
		args = append(args, filepath.Join("assets", filepath.FromSlash(s)))
	}
	out, err := exec.Command(node, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var names []string
	if err := json.Unmarshal(out, &names); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, want := range []string{"PlotView", "viewWindow", "zoomWindow",
		"spectrum.feed", "spectrum.onClick", "spectrum.onFrame", "spectrum.onReset", "spectrum.onLevels", "spectrum.setLevels", "spectrum.scale",
		"spectrum.setPeak", "spectrum.peak", "spectrum.setSmoothing", "spectrum.smoothing", "spectrum.setZoom", "spectrum.zoom",
		"spectrum.select", "spectrum.selected", "spectrum.setFollow", "spectrum.follow", "spectrum.fmtMHz", "spectrum.view",
		"waterfall.setPalette", "waterfall.palette", "waterfall.setRange", "waterfall.range", "waterfall.setBands", "waterfall.bands",
		"waterfall.setLevelControl", "waterfall.levelControl", "waterfall.onLevels",
		"levels.apply", "levels.current", "levels.setManual", "levels.save",
		"period.range", "period.step", "period.defaults", "period.mount", "setshell.state", "setshell.matches", "setshell.mount", "setshell.layoutOf", "identity.open", "identity.status", "identity.validate", "identity.nextSerial", "identity.busyText",
		"appstyle.start", "appstyle.get", "appstyle.set", "appstyle.bind", "appstyle.hosted", "appstyle.embedded", "appstyle.onChange"} {
		if !slices.Contains(names, want) {
			t.Errorf("the kit no longer exports AB.%s", want)
		}
	}
}

func TestOverlay_ComposesHostAndKit(t *testing.T) {
	host := fstest.MapFS{
		"index.html":      {Data: []byte("<main>\n  <!--plotkit:plots-->\n  <!--plotkit:popups-->\n</main>\n")},
		"css/app.css":     {Data: []byte("a{}\n/* plotkit:css */\nb{}\n")},
		"locales/en.json": {Data: []byte(`{"app.title":"A <b> & c"}`)},
	}
	got, err := Overlay(host)
	if err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		b, err := fs.ReadFile(got, p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if h := read("index.html"); !strings.Contains(h, `id="panels"`) || !strings.Contains(h, `id="specMenu"`) || strings.Contains(h, "plotkit:") {
		t.Errorf("markup not composed:\n%s", h)
	}
	if c := read("css/app.css"); !strings.HasPrefix(c, "a{}\n") || !strings.HasSuffix(c, "\nb{}\n") || !strings.Contains(c, ".spec-menu{") {
		t.Errorf("style sheet not composed:\n%s", c)
	}
	if l := read("locales/en.json"); !strings.Contains(l, `"A <b> & c"`) || !strings.Contains(l, `"spec.peak"`) {
		t.Errorf("translations not merged:\n%s", l)
	}
	for _, s := range Scripts {
		read(s)
	}
}

func TestOverlay_RefusesASecondSource(t *testing.T) {
	for name, host := range map[string]fstest.MapFS{
		"script": {"js/spectrum.js": {Data: []byte("x")}},
		"key":    {"locales/en.json": {Data: []byte(`{"spec.peak":"x"}`)}},
	} {
		if _, err := Overlay(host); err == nil {
			t.Errorf("%s: a duplicate was accepted", name)
		}
	}
}
