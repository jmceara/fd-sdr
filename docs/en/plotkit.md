# Plot kit (spectrum and waterfall)

*[Português](../pt/plotkit.md)*

`plotkit` is the one source of the spectrum and waterfall shared by the web interfaces built on this
library: scripts, style sheet, markup, translations, the binary spectrum frame and the display settings.
Applications use it; they never copy it.

## Go side

| Name | What it is |
|---|---|
| `Overlay(files)` | the web files of a page: yours composed with the kit's (see below) |
| `Params`, `Frame`, `AppendFrame`, `Pacer` | the `ws/spectrum` query, the binary frame (40-byte header, one byte per bin, max-pooled to the asked width) and the stride degradation for slow clients |
| `Display` | the levels section of a configuration (`levels`, `spectrum_top_db`, `spectrum_range_db`, `waterfall_min_db`, `waterfall_max_db`, `waterfall_height_px`) with `Validate` |

The WebSocket handler itself belongs to the application: only it knows where the frames come from.

## Composing the page

`Overlay` adds the kit's scripts (`plotkit.Scripts`), merges the kit's translations into
`locales/{en,pt,es}.json` and replaces these marker lines of your files:

| Marker | In | Becomes |
|---|---|---|
| `<!--plotkit:plots-->` | `.html`, inside an element with `id="specWrap"` (class `spec-wrap`) | control bar, band tabs, panel template |
| `<!--plotkit:popups-->` | `.html`, at the end of the same element | tooltip and context menu |
| `<!--plotkit:settings-->` | `.html`, in your settings page | the two waterfall switches |
| `/* plotkit:css */` | `.css` | the kit's rules |

A script or translation key of yours that collides with one of the kit's is an error.

Load order: `appstyle.js` (before the script that starts your page), `plotview.js`, `spectrum.js`, `waterfall.js`, your
host script, ..., `levels.js`, `period.js`, `setshell.js`, `identity.js`, then Alpine.js.

## Host contract

Everything below is read from the global `AB`.

| Item | The kit expects |
|---|---|
| `AB.t(key, params)` | the translated string; your locales must have `status.no_device` |
| `AB.i18n.lang()`, `AB.i18n.apply(root)` | the language (`en`, `pt`, `es`) and the translation of a cloned panel |
| `AB.lsGet(key)`, `AB.lsSet(key, value)` | per-browser choices (keys `ab-*`) that never throw |
| `AB.api.wsUrl(path)` | the URL of `ws/spectrum?device&width&fps` (binary frames; the page may send `{"fps","width"}`) |
| `AB.app.onTab(fn)`, `AB.app.onStatus(fn)` | `fn` after a view change; `fn(status)` on every poll |
| `AB.app.advanced()` | whether band edges can be dragged |
| status | `{engine: {devices: [{id, state, mode, centre_hz, sample_rate}], channels: [{id, device, open}]}}`; `mode` `"scan"` for a scanning receiver |
| `AB.events` (optional) | `on(fn)`, `connected()`; frames `{t:"lvl", dev, ch:{id:[level, floor, open]}}`, `{t:"sq", ch, open}`, `{t:"plan"}`, `{t:"closed"}` |
| `AB.config.get()`, `AB.config.update(fn)` | promises over your configuration document; the kit reads and writes its `display` section (`levels.js`) |
| `AB.plotHost.active()` | whether the plots are on screen for somebody allowed to see them |
| `AB.plotHost.loadMarkers()` | a promise of the channels drawn over the plots: `[{id, label, freq_hz, advanced: {bandwidth_hz}, live: {device}}]` |
| `AB.plotHost.saveWidth(channel, widthHz)` | a promise; the channel object is the one `loadMarkers` gave |
| `AB.plotHost.menu({hz, dev, marker})` | the entries of the right-click menu, `[{text, run}]`; empty means no menu |
| settings page component | `wfBands`, `wfLevel`, `saveWfBands()`, `saveWfLevel()` (only if you use the settings marker) |
| CSS variables | `--radius-lg`, `--border`, `--accent`; body class `advanced` with `.adv` / `.adv-hide` |

The kit gives back `AB.spectrum`, `AB.waterfall`, `AB.levels`, `AB.PlotView`, `AB.viewWindow`,
`AB.zoomWindow` and the Alpine component `abSpecBar`, and dispatches the document events
`ab:spectrum-click`, `ab:spec-level`, `ab:wf-level` and `ab:peak`.

## Period filter (`period.js`)

A page that shows counters picks its period with `AB.period` (no plot needed): today, an exact day,
month or year, a range of hours of one day, or two moments, with a heat calendar of a count per day or
month. Times are the browser's local time.

| Call | What it does |
|---|---|
| `AB.period.mount(el, o)` | draws the filter in `el`; returns `{range(), redraw()}` |
| `o.key` | the `AB.lsSet` key where the choice is remembered |
| `o.series(from, to, step)` | a promise of `[{time, n}]` (`step` = `day` or `month`): the colours of the calendar and of the month strip |
| `o.start()` | the `Date` of the first count, or `null` (the years offered) |
| `o.onChange(range)` | called after every change |
| `AB.period.range(state, now)` | `{from, to, step, label}`: `step` is `hour` (a day, a range of hours, a short custom period), `day` (a month, a long custom period) or `month` (a year) |

It uses `AB.t`, `AB.i18n.lang`, `AB.lsGet`, `AB.lsSet` and, when present, `AB.count(n)` to write a
number; its strings are the kit's `per.*` keys and its styles (`.period`, `.cal`, `.strip`, and the
counter boxes `.counters`, `.counter`, `.fam-h`, `.flabel`, `.since`) come with the kit's style sheet.
It also needs the CSS variables `--surface2`, `--text`, `--text2`, `--text3`, `--radius`, `--danger`
and the host classes `.seg2`, `.field`, `.chips`, `.btn.sm`.

## Settings shell (`setshell.js`)

A settings page uses `AB.setshell` to show one panel per area with a navigation beside it (a row of tabs
when the page is narrower than 900 px), a search over every setting and a sticky bar **Cancel / Apply /
Save** with its state: *No pending changes*, *Changed, not applied yet* or *Applied, not saved* (in use
now, lost on restart), and a one-line legend. The page decides what the buttons do and when the form is
changed; the shell draws and calls.

| Call | What it does |
|---|---|
| `AB.setshell.mount(root, o)` | turns the children of `root` with class `set-sec` into panels; returns `{set(dirty, applied), refresh(), go(id), current()}` |
| a section | `class="card set-sec" data-sec="id" data-ic="icon"`: its first `h3` is the title, its `.desc` the line under it; its settings are the `.field`, `.opt` and `[data-set-item]` elements |
| a written frame | the page may write `.set-content` (holding the sections) and optionally `.set-head`, `.set-nav`, `.unsaved` itself: then nothing is moved, which keeps the bindings of a framework such as Alpine.js in place |
| `o.key` | the `AB.lsSet` key where the panel shown is remembered |
| `o.apply()`, `o.save()`, `o.cancel()` | the buttons (each may return a promise; the bar is busy until it settles) |
| `AB.setshell.state(dirty, applied)` | `{key, cancel, apply, save}`: the line of the bar and which buttons work |
| `AB.setshell.matches(text, q)` | the search rule: any case, accents ignored |

The navigation follows the page layout (`data-layout` of the root element, see below) and changes with it:
`sidebar` (or none) a column beside the panel, `standard` a row of tabs above it, `accordion` every area as a header
that opens in place, `hub` a grid of cards (icon, title, description) above the panel, `wizard` numbered steps with
Previous / Next under the panel. A search shows every matching area in all of them. `AB.setshell.layoutOf(v)` gives
the style for a layout value.

A section the page hides itself (the `hidden` attribute or a rule of its own style sheet, such as an
advanced-only class) is left out of the navigation and of the search; call `refresh()` after showing or
hiding one, or after a language change (a change of the `class` of `body` refreshes it by itself).
Its strings are the kit's `sb.*` keys; it uses `AB.t`, `AB.lsGet`, `AB.lsSet`, the CSS variables
`--surface`, `--surface2`, `--border`, `--accent`, `--text`, `--text2`, `--text3`, `--radius`, `--warn`
and the host classes `.card`, `.card-h`, `.card-b`, `.btn.sm`, `.btn.primary`, `.small`, `.muted`.

## Rename-a-dongle dialog (`identity.js`)

The dialog of package `eeprom` (see [Renaming a dongle](eeprom.md)): the same in every application. The host mounts the
package's HTTP handler under `devices/identity` and calls `AB.identity.open({index, serial, name})` from a button; the button
is better disabled while `AB.identity.status()` answers `available: false` (`rtl_eeprom` missing; the dialog itself then
shows the install hint for the system and offers nothing else). The order of the dialog is the order of the safeguards: the
server proves the dongle is free first; then the risks are said plainly and the person types the serial the dongle will have;
only then is the EEPROM written. Afterwards it asks for the replug and verifies.

| Call | What it does |
|---|---|
| `AB.identity.status()` | promise of `{available, os, hint, pending}` (cached 20 s) |
| `AB.identity.open(o)` | the dialog; a promise of `{renamed, serial}` when it closes |
| `AB.identity.validate(form, ctx)`, `nextSerial(taken)`, `busyText(b)` | the pure rules, tested without a browser |

The host's `AB.api` must reject with an error that has `code` and `body` (the decoded answer); `identity.*` strings come with
the kit's translations.

## Look of the page (`appstyle.js`)

`AB.appstyle` gives every application the same choices of look: a colour theme (`auto` = follow the system, `dark`,
`light`, `radar`, `ocean`, `terminal`, `cyberpunk`, `nord`, `forest`, `modern`), a layout (`standard`, `sidebar`,
`accordion`, `wizard`, `hub`) and a density (`comfortable`, `compact`). They are written on the root element as
`data-theme` (`light` or `dark`, the family your style sheet knows), `data-palette` (the theme; the kit's style sheet
holds the palettes beyond light and dark), `data-layout` and `data-density`.

| Call | What it does |
|---|---|
| `AB.appstyle.start(prefix)` | applies the look; alone, the choices remembered under `<prefix>-theme`, `<prefix>-layout`, `<prefix>-density` (through `AB.lsGet`) |
| `AB.appstyle.set(kind, value)` | changes and remembers one (`kind` = `theme`, `layout` or `density`); nothing while hosted |
| `AB.appstyle.get(kind)` | the value in force |
| `AB.appstyle.bind(root)` | fills and wires the `select[data-style="theme|layout|density"]` inside `root` (texts: the kit's `look.*` keys) |
| `AB.appstyle.onChange(fn)` | `fn(kind, value)` after a change, also one that comes from the host |
| `AB.appstyle.embedded()`, `hosted()` | the address asks for embed mode (`embed=1`); the look comes from a host page |

**Inside a host application.** When the address has `embed=1` and the page is in a same-origin frame, the look is the
host's: its colour tokens (`--bg`, `--surface`, `--surface2`, `--border`, `--accent`, `--accent2`, `--danger`, `--warn`,
`--success`, `--text`, `--text2`, `--text3`, `--shadow`, `--radius`, `--radius-lg`) are copied as inline properties,
`data-theme` is the family of its background, and its `data-layout` and `data-density` attributes are followed. A
change in the host is followed at once; nothing is remembered, and `set` does nothing. Without a reachable host the
`theme=light|dark` of the address is used.

**Sidebar layout.** Wrap the page's tabs and pages as `.app-row > .tabs + .app-body`: on a screen at least 900 px wide
the tabs become a menu beside the content that sticks under the top edge and never scrolls by itself; a narrower
screen keeps the row of tabs. The other layouts keep the tabs and change only the settings navigation (above).
**Compact density** tightens the text and the `.card-h`, `.card-b`, `.tabs button` and `.page-head` boxes.

