package plotkit

import (
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// appstyleScript loads appstyle.js in stub pages: alone (the remembered choices are applied and kept, unknown values
// fall back to the defaults) and inside a host page (the host's tokens, layout and density are copied, live, and the
// page's own choices are ignored).
const appstyleScript = `
"use strict";
const fs = require("fs"), vm = require("vm");
const src = fs.readFileSync(process.argv[2], "utf8");
const eq = (a, b, what) => { if (JSON.stringify(a) !== JSON.stringify(b)) { console.error(what + ": " + JSON.stringify(a) + " != " + JSON.stringify(b)); process.exit(1); } };

function element() {
  const attrs = {}, style = {};
  return {
    attrs, style: { setProperty(k, v) { style[k] = v; }, removeProperty(k) { delete style[k]; }, all: style },
    setAttribute(k, v) { attrs[k] = String(v); }, removeAttribute(k) { delete attrs[k]; }, getAttribute(k) { return k in attrs ? attrs[k] : null; }
  };
}
function page(search, store, parent) {
  const html = element();
  const win = {
    location: { search }, matchMedia: () => ({ matches: true }),
    document: { documentElement: html },
    AB: { lsGet: (k) => (k in store ? store[k] : null), lsSet: (k, v) => { store[k] = v; }, t: (k) => k }
  };
  win.window = win;
  win.parent = parent || win;
  win.MutationObserver = function (fn) { this.observe = () => { (win._observers = win._observers || []).push(fn); }; };
  vm.createContext(win);
  vm.runInContext(src, win, { filename: "appstyle.js" });
  return { win, html, S: win.AB.appstyle };
}

// pure helpers
let p = page("", {});
eq(p.S.clean("layout", "sidebar"), "sidebar", "a known layout");
eq(p.S.clean("layout", "bogus"), "standard", "an unknown layout is the default");
eq(p.S.clean("theme", "nord"), "nord", "a known theme");
eq(p.S.family("light"), "light", "light is light");
eq(p.S.family("radar"), "dark", "the other palettes are dark");
eq(Math.round(p.S.luminance("#ffffff") * 100), 100, "white");
eq(Math.round(p.S.luminance("rgb(0, 0, 0)") * 100), 0, "black");
eq(p.S.luminance("rgba(0,0,0,0)"), null, "transparent says nothing");
eq(p.S.THEMES.length, 10, "automatic plus nine themes");
eq(p.S.LAYOUTS, ["standard", "sidebar", "accordion", "wizard", "hub"], "the five layouts");

// alone: the remembered choices
const store = { "x-theme": "radar", "x-layout": "sidebar", "x-density": "nonsense" };
p = page("", store);
p.S.start("x");
eq([p.html.attrs["data-theme"], p.html.attrs["data-palette"], p.html.attrs["data-layout"], p.html.attrs["data-density"]], ["dark", "radar", "sidebar", "comfortable"], "remembered look applied");
let seen = [];
p.S.onChange((k, v) => seen.push(k + "=" + v));
p.S.set("theme", "light");
eq([p.html.attrs["data-theme"], "data-palette" in p.html.attrs, store["x-theme"]], ["light", false, "light"], "light needs no palette and is kept");
p.S.set("layout", "hub");
eq([p.html.attrs["data-layout"], store["x-layout"]], ["hub", "hub"], "layout kept");
p.S.set("layout", "standard");
eq(store["x-layout"], "", "the default is not stored");
p.S.set("theme", "auto");
eq(["data-theme" in p.html.attrs, "data-palette" in p.html.attrs], [false, false], "automatic leaves the page to the system");
eq(seen, ["theme=light", "layout=hub", "layout=standard", "theme=auto"], "listeners told");
eq(p.S.hosted(), false, "not hosted");

// embedded: the host's look, live
const host = element();
host.setAttribute("data-theme", "ocean");
host.setAttribute("data-layout", "sidebar");
const hostTokens = { "--bg": "#080e1e", "--surface": "#0d1b2a", "--accent": "#00b4d8" };
const parent = { document: { documentElement: host, body: {} }, getComputedStyle: () => ({ getPropertyValue: (k) => hostTokens[k] || "", backgroundColor: "" }) };
const own = { "x-layout": "wizard", "x-theme": "light" };
p = page("?embed=1&theme=light", own, parent);
p.S.start("x");
eq(p.S.hosted(), true, "hosted");
eq([p.html.attrs["data-theme"], "data-palette" in p.html.attrs, p.html.attrs["data-layout"], p.html.attrs["data-density"]], ["dark", false, "sidebar", "comfortable"], "host look, not the page's own");
eq([p.html.style.all["--bg"], p.html.style.all["--accent"], "--text" in p.html.style.all], ["#080e1e", "#00b4d8", false], "host tokens copied, missing ones left out");
p.S.set("layout", "hub");
eq([p.html.attrs["data-layout"], own["x-layout"]], ["sidebar", "wizard"], "the page cannot change a hosted look");
seen = [];
p.S.onChange((k, v) => seen.push(k + "=" + v));
host.setAttribute("data-layout", "accordion");
host.setAttribute("data-density", "compact");
hostTokens["--bg"] = "#f0f6ff";
p.win._observers.forEach((fn) => fn());
eq([p.html.attrs["data-layout"], p.html.attrs["data-density"], p.html.attrs["data-theme"], p.html.style.all["--bg"]], ["accordion", "compact", "light", "#f0f6ff"], "host change followed");
eq(seen.slice(0, 2), ["layout=accordion", "density=compact"], "listeners told of the host change");

// embed=1 with no reachable host: the theme of the address, the default layout
p = page("?embed=1&theme=light", {});
p.S.start("x");
eq([p.html.attrs["data-theme"], p.html.attrs["data-layout"], p.S.hosted()], ["light", "standard", false], "embedded without a host");
console.log("ok");
`

func TestAppStyleWithoutABrowser(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH; the runtime check needs it")
	}
	script := filepath.Join(testtmp.Dir(t), "appstyle_check.js")
	if err := os.WriteFile(script, []byte(appstyleScript), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, script, filepath.Join("assets", "js", "appstyle.js")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Every palette the script offers beyond the page's own light and dark has its rules in the style sheet.
func TestAppStylePalettesExist(t *testing.T) {
	b, err := embedded.ReadFile("assets/css/plotkit.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"radar", "ocean", "terminal", "cyberpunk", "nord", "forest", "modern"} {
		if !strings.Contains(string(b), `:root[data-palette="`+p+`"][data-theme]{`) {
			t.Errorf("no palette %s", p)
		}
	}
	for _, want := range []string{`:root[data-layout="sidebar"] .app-row>.tabs`, `:root[data-density="compact"]`, `.set-shell[data-set-layout="accordion"]`, `.set-shell[data-set-layout="hub"]`, `.set-shell[data-set-layout="wizard"]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("plotkit.css lacks %s", want)
		}
	}
}
