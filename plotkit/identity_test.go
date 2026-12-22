package plotkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmceara/fd-sdr/internal/testtmp"
)

// identityScript loads identity.js in a bare page (no DOM) and checks the rules of the form: what makes Write available,
// the serial suggested, the sentences of the reasons a dongle is busy.
const identityScript = `
"use strict";
const fs = require("fs"), vm = require("vm");
const win = { AB: { t: (k, p) => k + (p ? JSON.stringify(p) : "") } };
win.window = win;
vm.createContext(win);
vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), win, { filename: "identity.js" });
const I = win.AB.identity;
const eq = (a, b, what) => { if (JSON.stringify(a) !== JSON.stringify(b)) { console.error(what + ": " + JSON.stringify(a) + " != " + JSON.stringify(b)); process.exit(1); } };

const cur = { serial: "00000001", manufacturer: "Realtek", product: "RTL2838UHIDIR" };
const ctx = { taken: ["00000002", "ABCD0003"], current: cur };
const ok = { serial: "ADSB0001", manufacturer: "", product: "", confirm: "ADSB0001", ack: true };

eq(I.validate(ok, ctx).ready, true, "a valid form with the typed confirmation and the box ticked can be written");
eq(I.validate(Object.assign({}, ok, { ack: false }), ctx).ready, false, "the box must be ticked");
eq(I.validate(Object.assign({}, ok, { confirm: "adsb0001" }), ctx).ready, false, "the confirmation is exact, case included");
eq(I.validate(Object.assign({}, ok, { confirm: "" }), ctx).ready, false, "nothing is typed yet");
eq(I.validate(Object.assign({}, ok, { serial: "ab cd" , confirm: "ab cd"}), ctx).errors.serial, "identity.err_serial", "bad serial");
eq(I.validate(Object.assign({}, ok, { serial: "abcd0003", confirm: "abcd0003" }), ctx).errors.serial, "identity.err_taken", "another dongle has it, case ignored");
eq(I.validate(Object.assign({}, ok, { serial: "123456789", confirm: "123456789" }), ctx).errors.serial, "identity.err_serial", "9 characters");
eq(I.validate(Object.assign({}, ok, { manufacturer: "a;b" }), ctx).errors.manufacturer, "identity.err_text", "bad manufacturer text");
eq(I.validate(Object.assign({}, ok, { product: "x".repeat(25) }), ctx).errors.product, "identity.err_text", "25 characters");
eq(I.validate(Object.assign({}, ok, { serial: "00000001", confirm: "00000001" }), ctx).changed, false, "the same serial changes nothing");
eq(I.validate(Object.assign({}, ok, { serial: "00000001", confirm: "00000001" }), ctx).ready, false, "nothing changes: nothing to write");
// only the texts change: the confirmation is the serial the dongle has now
const texts = { serial: "", manufacturer: "FD Labs", product: "", confirm: "00000001", ack: true };
eq(I.validate(texts, ctx).final, "00000001", "the serial stays");
eq(I.validate(texts, ctx).ready, true, "a texts-only change is confirmed with the current serial");
eq(I.nextSerial(["00000002", "00000003"]), "00000004", "next free serial");
eq(I.nextSerial([]), "00000002", "first suggestion");
eq(I.nextSerial(["00000002"]), "00000003", "skips the taken one");
eq(I.busyText({ kind: "claim", owner: "airband" }).includes("airband"), true, "claim");
eq(I.busyText({ kind: "process", owner: "dump1090", pid: 4 }).includes("dump1090"), true, "process");
eq(I.busyText({ kind: "open", detail: "usb" }).includes("usb"), true, "open");
console.log("ok");
`

func TestIdentityLogicWithoutABrowser(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH; the runtime check needs it")
	}
	script := filepath.Join(testtmp.Dir(t), "identity_check.js")
	if err := os.WriteFile(script, []byte(identityScript), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, script, filepath.Join("assets", "js", "identity.js")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("%v\n%s", err, out)
	}
}
