package plotkit

import (
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// periodScript loads period.js in a bare page and checks the periods it computes, the steps back and forward,
// and that a mounted filter remembers the choice and asks the heat calendar's series in the host's shape.
const periodScript = `
"use strict";
const fs = require("fs"), vm = require("vm");
const store = {};
const win = { AB: { t: (k, p) => (p ? k + JSON.stringify(p) : k), i18n: { lang: () => "en" },
  lsGet: (k) => (k in store ? store[k] : null), lsSet: (k, v) => { store[k] = v; } }, Promise, Date, JSON, Math };
win.window = win;
vm.createContext(win);
vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), win, { filename: "period.js" });
const P = win.AB.period;
const eq = (a, b, what) => { if (JSON.stringify(a) !== JSON.stringify(b)) { console.error(what + ": " + JSON.stringify(a) + " != " + JSON.stringify(b)); process.exit(1); } };
const now = new Date(2026, 11, 9, 14, 32);
const S = (o) => Object.assign(P.defaults(now), o);
const span = (r) => [r.from.getTime(), r.to.getTime(), r.step];

eq(span(P.range(S({ mode: "today" }), now)), [new Date(2026, 11, 9).getTime(), new Date(2026, 11, 10).getTime(), "hour"], "today");
eq(span(P.range(S({ mode: "day", day: "2024-02-29" }), now)), [new Date(2024, 1, 29).getTime(), new Date(2024, 2, 1).getTime(), "hour"], "a leap day");
eq(span(P.range(S({ mode: "month", month: "2026-12" }), now)), [new Date(2026, 11, 1).getTime(), new Date(2027, 0, 1).getTime(), "day"], "a month");
eq(span(P.range(S({ mode: "year", year: "2025" }), now)), [new Date(2025, 0, 1).getTime(), new Date(2026, 0, 1).getTime(), "month"], "a year");
eq(span(P.range(S({ mode: "hours", hday: "2026-12-08", hFrom: 18, hTo: 6 }), now)), [new Date(2026, 11, 8, 6).getTime(), new Date(2026, 11, 8, 19).getTime(), "hour"], "hours in any order, the last one included");
eq(P.range(S({ mode: "custom", from: "2026-11-01T00:00", to: "2026-12-01T00:00" }), now).step, "day", "long custom period by day");
eq(span(P.range(S({ mode: "custom", from: "2026-12-05T00:00", to: "2026-12-01T00:00" }), now)), [now.getTime() - 7 * 864e5, now.getTime(), "day"], "a reversed custom period: the last 7 days");

const m = S({ mode: "month", month: "2026-12" }); P.step(m, 1); eq(m.month, "2027-01", "next month over the year");
const d = S({ mode: "day", day: "2026-03-01" }); P.step(d, -1); eq(d.day, "2026-02-28", "previous day over the month");

// a mounted filter: a click on "Month" is remembered and announced, and the strip of the year asks a series by month
const listeners = {};
const el = { innerHTML: "", addEventListener: (k, f) => { listeners[k] = f; }, contains: () => true };
const asked = [], changes = [];
P.mount(el, { key: "k", series: (from, to, step) => { asked.push(step); return Promise.resolve([{ time: new Date(2026, 3, 1).toISOString(), n: 7 }]); },
  onChange: (r) => changes.push(r.step) });
eq(el.innerHTML.includes('data-pmode="month"'), true, "the modes are drawn");
const btn = (ds) => ({ dataset: ds, closest: function () { return this; } });
listeners.click({ target: btn({ pmode: "month" }) });
eq(JSON.parse(store.k).mode, "month", "the choice is remembered");
eq(changes, ["day"], "the change is announced with its step");
eq(asked, ["month"], "the strip of the year asks its series by month");
setTimeout(() => {
  eq(el.innerHTML.includes("<small>7</small>"), true, "the count of the series is drawn");
  const again = P.mount({ innerHTML: "", addEventListener() {}, contains: () => true }, { key: "k" });
  eq(again.range().step, "day", "a second visit starts from the remembered choice");
  console.log("ok");
}, 0);
`

func TestPeriodFilterLogicWithoutABrowser(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH; the runtime check needs it")
	}
	script := filepath.Join(testtmp.Dir(t), "period_check.js")
	if err := os.WriteFile(script, []byte(periodScript), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, script, filepath.Join("assets", "js", "period.js")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("%v\n%s", err, out)
	}
}
