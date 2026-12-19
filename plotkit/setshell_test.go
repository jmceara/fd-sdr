package plotkit

import (
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// setshellScript loads setshell.js in a bare page and checks the bar's three states (which buttons work in each)
// and the search match (any case, accents ignored, an empty search matches everything).
const setshellScript = `
"use strict";
const fs = require("fs"), vm = require("vm");
const win = { AB: { t: (k) => k } };
win.window = win;
vm.createContext(win);
vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), win, { filename: "setshell.js" });
const S = win.AB.setshell;
const eq = (a, b, what) => { if (JSON.stringify(a) !== JSON.stringify(b)) { console.error(what + ": " + JSON.stringify(a) + " != " + JSON.stringify(b)); process.exit(1); } };

eq(S.state(false, false), { key: "sb.idle", cancel: false, apply: false, save: false }, "nothing pending: every button off");
eq(S.state(true, false), { key: "sb.dirty", cancel: true, apply: true, save: true }, "changed: all three work");
eq(S.state(false, true), { key: "sb.applied", cancel: true, apply: false, save: true }, "applied: Apply has nothing left to do");
eq(S.state(true, true).key, "sb.dirty", "a new change after Apply is 'changed' again");

eq(S.matches("Keep messages for 30 days", "RETENTION"), false, "no match");
eq(S.matches("Retenção das mensagens", "retencao"), true, "accents and case are ignored");
eq(S.matches("Watch emergency 121.500 MHz", "121.5"), true, "a value is found too");
eq(S.matches("anything", "   "), true, "an empty search matches everything");
eq([S.layoutOf("hub"), S.layoutOf(null), S.layoutOf("bogus")], ["hub", "sidebar", "sidebar"], "the navigation follows a known layout");
eq(S.ICONS.includes("gear") && S.ICONS.includes("warn"), true, "the icon names are listed");
console.log("ok");
`

func TestSettingsShellLogicWithoutABrowser(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH; the runtime check needs it")
	}
	script := filepath.Join(testtmp.Dir(t), "setshell_check.js")
	if err := os.WriteFile(script, []byte(setshellScript), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, script, filepath.Join("assets", "js", "setshell.js")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("%v\n%s", err, out)
	}
}
