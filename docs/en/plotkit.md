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

Load order: `plotview.js`, `spectrum.js`, `waterfall.js`, your host script, ..., `levels.js`, `period.js`, `setshell.js`,
then Alpine.js.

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

A section the page hides itself (the `hidden` attribute or a rule of its own style sheet, such as an
advanced-only class) is left out of the navigation and of the search; call `refresh()` after showing or
hiding one, or after a language change (a change of the `class` of `body` refreshes it by itself).
Its strings are the kit's `sb.*` keys; it uses `AB.t`, `AB.lsGet`, `AB.lsSet`, the CSS variables
`--surface`, `--surface2`, `--border`, `--accent`, `--text`, `--text2`, `--text3`, `--radius`, `--warn`
and the host classes `.card`, `.card-h`, `.card-b`, `.btn.sm`, `.btn.primary`, `.small`, `.muted`.

