/* Plot kit: the waterfall, the plot under the spectrum.
 *
 * Mechanics ported from SatWebReceiver (a bounded history of spectrum rows kept as quantised bytes so the palette,
 * the level range and the zoom can change over rows already received; the image scrolls: each row pushes it down and
 * is painted at the top). The "receiver" palette is
 * seven colour stops interpolated into 256 entries, the level maps -95..-45 dB onto them, a row is one
 * `dpr`-pixel scroll of the canvas onto itself plus `round(dpr)` lines painted at the top, and a row is drawn at full
 * horizontal resolution (one column per pixel, the maximum of the bins it covers so a narrow carrier keeps its colour). The empty image is the plot background (#070b16).
 *
 * Two halves. DATA: one history PER BAND. A scanning dongle moves from window to window; each window (identified
 * by the centre and the span its frames announce, rounded to 1 kHz) keeps its own history of up to CAPACITY rows, fed by
 * AB.spectrum.onFrame, so nothing is erased when the scan leaves a band. PAINTING: one Painter per panel (the page shows one
 * spectrum+waterfall panel per band, see spectrum.js); a Painter draws the history of the band it is given.
 *
 * Fluid without stripes. The dongle can only look at one window at a time, so a band has no new data between
 * visits. While the dongle is elsewhere (scanning only) the band keeps scrolling at its own pace by HOLDING its last row at
 * full brightness (nothing dimmed, nothing invented: it is the last real picture). When the next real frame arrives, the
 * first FADE_ROWS rows are cross-faded from the held row to the new frame (a linear mix in dB), so there is no hard line.
 *
 *   new AB.waterfall.Painter(wfCanvas, bandsCanvas)   one panel's waterfall; .show(band) .draw(win) .levelAt(hz, y) .drawBands(markers, win, version)
 *   AB.waterfall.windows()            the bands to draw, lowest frequency first: [{key, label, centreHz, spanHz, live, rows}]
 *                                     (a fixed dongle: only the band its frames come from)
 *   AB.waterfall.band(key)            the band record {hist, last, at, ...} or null
 *   AB.waterfall.current(key)         the dongle is on this band now
 *   AB.waterfall.advance()            once per animation frame: the held rows that are due for every band
 *   AB.waterfall.indicator(st, key, nowMs)  the panel's live / "N s ago" state, text refreshed at most once per second
 *   AB.waterfall.setScanning(on)      the dongle scans (from the status): bands the dongle has left are "held"
 *   AB.waterfall.setPalette(name)     "receiver" | "classic" | "viridis" | "heat" | "grayscale"
 *   AB.waterfall.setRange(min, max)   the manual level range painted (default -95..-45 dBFS, the design's); false when refused
 *
 * Levels. Automatic by default: every band follows its own noise floor (the frames' noiseDb, smoothed), and the colours run from
 * AUTO_BELOW dB under it to AUTO_ABOVE dB over it; the base moves only when the floor has moved AUTO_STEP dB or more, so a
 * smart-gain step or a new band repaints once instead of trembling. autoLevels(key) also gives the spectrum its automatic scale.
 * Manual (Settings > Waterfall, "Manual levels"): the range the sliders beside the waterfall set. The mode and the values live in
 * the configuration (display, see AB.levels in levels.js), not in the browser:
 *   AB.waterfall.setLevelControl(on)  manual (true) or automatic levels
 *   AB.waterfall.onLevels(fn)         fn() after a change made here (the sliders): AB.levels saves it
 * Both announce themselves with the document event "ab:wf-level" ({on, minDb, maxDb}) for the sliders.
 *
 * One optional addition with its own switch in Settings > Waterfall, OFF by default (off = the design):
 *   AB.waterfall.setBands(on)         the channel bands over every waterfall (a transparent canvas over each); remembered as ab-wf-bands
 */
(function (g) {
  "use strict";
  var AB = (g.AB = g.AB || {});
  var d = g.document;

  var CAPACITY = 2048;                       // rows kept: more than the lines of a tall screen
  var BG_RGB = [7, 11, 22];                  // #070b16, the empty image
  var DEFAULT_RANGE = { minDb: -95, maxDb: -45 };
  var MAX_LIVE_ROWS = 6;                     // more new rows than this and the image is repainted instead of scrolled
  var NAMES = ["receiver", "classic", "viridis", "heat", "grayscale"];
  var AUTO_BELOW = 6, AUTO_ABOVE = 36;       // automatic colours: from the floor - 6 dB to the floor + 36 dB
  var AUTO_STEP = 3;                         // the automatic base moves when the smoothed floor moved this much (dB)
  var AUTO_ALPHA = 0.1;                      // smoothing of the floor, per frame
  var SPEC_ABOVE = 80, SPEC_RANGE = 100;     // automatic spectrum: top = floor + 80 dB, 100 dB tall

  // Colour stops. "receiver" is copied from the design (PAL); the others are the extra palettes of the Advanced bar.
  var STOPS = {
    receiver: [[7, 11, 22], [12, 28, 74], [20, 70, 150], [30, 150, 190], [90, 210, 200], [240, 230, 120], [255, 255, 255]],
    classic: [[0, 0, 24], [0, 40, 160], [0, 190, 220], [250, 230, 40], [235, 40, 30]],
    viridis: [[68, 1, 84], [59, 82, 139], [33, 145, 140], [94, 201, 98], [253, 231, 37]],
    heat: [[0, 0, 0], [120, 0, 0], [230, 80, 0], [255, 210, 40], [255, 255, 255]],
    grayscale: [[0, 0, 0], [255, 255, 255]]
  };

  function pack(r, g2, b) { return ((255 << 24) | (b << 16) | (g2 << 8) | r) >>> 0; } // bytes R,G,B,A in memory (little endian)

  // colorTable: 256 packed colours, interpolated between the stops exactly as the design builds its LUT.
  function colorTable(name) {
    var pal = STOPS[name] || STOPS.receiver, out = new Uint32Array(256);
    for (var i = 0; i < 256; i++) {
      var x = i / 255 * (pal.length - 1), k = Math.min(pal.length - 2, Math.floor(x)), f = x - k;
      var c = [0, 1, 2].map(function (j) { return Math.round(pal[k][j] + (pal[k + 1][j] - pal[k][j]) * f); });
      out[i] = pack(c[0], c[1], c[2]);
    }
    return out;
  }

  // colorIndex: the design's mapping, round((dB + 95) / 50 * 255) clamped to 0..255 (for the default range).
  function colorIndex(db, range) {
    var n = Math.round((db - range.minDb) / (range.maxDb - range.minDb) * 255);
    return n < 0 ? 0 : n > 255 ? 255 : n;
  }

  /* ---------- the history: newest first, a ring ---------- */
  function History(capacity) {
    this.cap = Math.max(1, capacity || CAPACITY);
    this.rows = new Array(this.cap);
    this.head = -1;
    this.len = 0;
    this.pushed = 0;     // rows added since creation (a painter scrolls by the difference)
    this.generation = 0; // changes when the history is emptied
  }
  History.prototype.push = function (f) {
    var i = (this.head + 1) % this.cap, row = this.rows[i], n = f.bins.length;
    if (!row || row.bins.length !== n) row = this.rows[i] = { bins: new Uint8Array(n) };
    row.bins.set(f.bins);
    row.centreHz = f.centreHz;
    row.spanHz = f.spanHz;
    row.floorDb = f.floorDb;
    row.stepDb = f.stepDb;
    row.held = !!f.held;
    this.head = i;
    this.len = Math.min(this.len + 1, this.cap);
    this.pushed++;
  };
  // at is the row `age` rows before the newest (0 = newest), or undefined past the history.
  History.prototype.at = function (age) {
    if (age < 0 || age >= this.len) return undefined;
    return this.rows[(this.head - age + this.cap * 2) % this.cap];
  };
  History.prototype.clear = function () {
    this.rows = new Array(this.cap);
    this.head = -1;
    this.len = 0;
    this.generation++;
  };

  /* ---------- one row -> one colour per canvas pixel ---------- */
  // rowColors fills out[0..W) with the colour of every DEVICE pixel column of the row for the window win: full horizontal resolution, no
  // blocks. A pixel that covers more than one bin takes the MAXIMUM of them (never the mean), so a narrow carrier keeps its colour; a
  // pixel that falls inside one bin repeats it; a pixel left of or right of the row's own span gets the background. Returns the number
  // of bins per pixel (for the tooltip).
  function rowColors(row, win, W, table, range, out) {
    var n = row.bins.length, bins = row.bins, span = win.endHz - win.startHz;
    var left = row.centreHz - row.spanHz / 2, bw = row.spanHz / n, perPx = span / W / bw;
    var bg = pack(BG_RGB[0], BG_RGB[1], BG_RGB[2]), x, i, lo, hi, m;
    for (x = 0; x < W; x++) {
      lo = Math.floor((win.startHz + x / W * span - left) / bw);
      hi = Math.max(lo + 1, Math.ceil((win.startHz + (x + 1) / W * span - left) / bw));
      if (hi <= 0 || lo >= n) { out[x] = bg; continue; }
      if (lo < 0) lo = 0;
      if (hi > n) hi = n;
      m = bins[lo];
      for (i = lo + 1; i < hi; i++) if (bins[i] > m) m = bins[i];
      out[x] = table[colorIndex(row.floorDb + m * row.stepDb, range)];
    }
    return perPx;
  }

  /* ---------- the bands (data) ---------- */
  var EMPTY = new History(1);
  var MAX_WINS = 16;                         // bands kept; the least recently updated goes first
  var HOLD_MIN_MS = 350, DEFAULT_ROW_MS = 1000 / 15;  // a band silent for this long (or 3 frame intervals) is "held"; the design draws at 15 Hz
  var CHIP_MS = 180000, PRUNE_MS = 600000;   // a band not heard from for this long leaves the page / the memory
  var FADE_ROWS = 6;                         // rows of the cross-fade from the held row to the first real frames
  var LIVE_MS = 4000;                        // windows(): a band is live while its frames are this fresh
  var LIVE_GRACE_MS = 1500;                  // the panel says "live" until the band has been silent this long (a fast scan revisits every band within it)
  var S = { wins: {}, liveKey: "", scanning: false, clock: null, bands: false, levelCtl: false, table: colorTable("receiver"), palette: "receiver",
    range: { minDb: DEFAULT_RANGE.minDb, maxDb: DEFAULT_RANGE.maxDb }, levelHooks: [] };

  function keyOf(centreHz, spanHz) { return Math.round(centreHz / 1000) + "/" + Math.round(spanHz / 1000); }
  function nowMs() { return S.clock ? S.clock() : Date.now(); }
  function mhz(hz) {
    var v = (hz / 1e6).toFixed(2);
    return AB.i18n && AB.i18n.lang && AB.i18n.lang() !== "en" ? v.replace(".", ",") : v;
  }
  function labelOf(w) { return mhz(w.centreHz - w.spanHz / 2) + "–" + mhz(w.centreHz + w.spanHz / 2) + " MHz"; }
  function rowMs(w) { return w.iv || DEFAULT_ROW_MS; }
  // isHeld: the dongle has left this band (scanning only), so what is drawn is the last known picture. A fixed dongle that goes
  // silent is not animated: nothing is invented.
  function isHeld(w, now) {
    return S.scanning && !!w && !!w.last && now - w.at > Math.max(HOLD_MIN_MS, 3 * rowMs(w));
  }
  function hold(key) {
    var w = S.wins[key];
    if (!w) return null;
    var now = nowMs();
    return isHeld(w, now) ? { ageMs: now - w.at } : null;
  }
  function prune(now) {
    var keys = Object.keys(S.wins), i, w;
    for (i = 0; i < keys.length; i++) {
      w = S.wins[keys[i]];
      if (now - w.at > PRUNE_MS && keys[i] !== S.liveKey) delete S.wins[keys[i]];
    }
    keys = Object.keys(S.wins);
    while (keys.length > MAX_WINS) {
      var old = null;
      for (i = 0; i < keys.length; i++) if (keys[i] !== S.liveKey && (!old || S.wins[keys[i]].at < S.wins[old].at)) old = keys[i];
      if (!old) break;
      delete S.wins[old];
      keys = Object.keys(S.wins);
    }
  }
  // windows: the bands to draw, lowest frequency first. A scanning dongle: every band heard from recently; a fixed one: its own band.
  function windows() {
    var now = nowMs(), out = [];
    Object.keys(S.wins).forEach(function (k) {
      var w = S.wins[k];
      if (S.scanning ? now - w.at > CHIP_MS && k !== S.liveKey : k !== S.liveKey) return;
      out.push({ key: k, label: labelOf(w), centreHz: w.centreHz, spanHz: w.spanHz, live: k === S.liveKey && !isHeld(w, now) && now - w.at < LIVE_MS, rows: w.hist.len });
    });
    out.sort(function (a, b) { return a.centreHz - b.centreHz; });
    return out;
  }
  function band(key) { return S.wins[key] || null; }
  // ageMs: time since the band's last real frame, or -1 when it has none.
  function ageMs(key) { var w = S.wins[key]; return w && w.last ? nowMs() - w.at : -1; }
  function setScanning(on) { S.scanning = !!on; }
  // current: the dongle is on this band now (the newest frame is from it), so only one band at a time says so.
  function current(key) { var w = S.wins[key]; return !!w && key === S.liveKey && nowMs() - w.at < LIVE_GRACE_MS; }

  // sameGeometry: two frames can be mixed bin by bin.
  function sameGeometry(a, b) {
    return !!a && !!b && a.bins.length === b.bins.length && a.centreHz === b.centreHz && a.spanHz === b.spanHz;
  }
  // fadeRow mixes the held row into the new frame: alpha runs 1/(N+1) ... N/(N+1) over FADE_ROWS rows, then the frame itself. The mix is
  // in dB (both rows are re-expressed on the frame's own level scale), so there is no hard bright line when the scan comes back.
  function fadeRow(fade, f) {
    fade.n++;
    if (fade.n > FADE_ROWS) return null;
    var a = fade.n / (FADE_ROWS + 1), from = fade.from, n = f.bins.length, bins = new Uint8Array(n);
    for (var i = 0; i < n; i++) {
      var v = (1 - a) * (from.floorDb + from.bins[i] * from.stepDb) + a * (f.floorDb + f.bins[i] * f.stepDb);
      var q = Math.round((v - f.floorDb) / f.stepDb);
      bins[i] = q < 0 ? 0 : q > 255 ? 255 : q;
    }
    return { bins: bins, centreHz: f.centreHz, spanHz: f.spanHz, floorDb: f.floorDb, stepDb: f.stepDb };
  }

  // push stores a frame in the history of its own band. Coming back from a hold, the first rows are cross-faded from the held row.
  function push(f) {
    var key = keyOf(f.centreHz, f.spanHz), now = nowMs(), w = S.wins[key];
    if (!w) { w = S.wins[key] = { key: key, centreHz: f.centreHz, spanHz: f.spanHz, hist: new History(CAPACITY), at: now, rowAt: now, iv: 0, last: null, lastRow: null, heldRow: null, fade: null }; }
    var gap = now - w.at;
    if (isHeld(w, now)) w.fade = sameGeometry(w.lastRow, f) ? { from: w.lastRow, n: 0 } : null;
    if (w.last && gap > 0 && gap < 250) w.iv = w.iv ? w.iv * 0.8 + gap * 0.2 : gap; // two frames of one dwell: the pace of this band (a longer gap is the scan away)
    w.at = w.rowAt = now;
    w.last = f;
    follow(w, f.noiseDb);
    w.heldRow = null;
    var row = w.fade ? fadeRow(w.fade, f) : null;
    if (!row) { row = f; w.fade = null; }
    w.hist.push(row);
    w.lastRow = row;
    S.liveKey = key;
    prune(now);
  }
  // follow smooths the band's noise floor and moves its automatic base only by whole AUTO_STEP jumps (no trembling repaint).
  function follow(w, noiseDb) {
    if (!isFinite(noiseDb)) return;
    w.noise = w.noise == null ? noiseDb : w.noise + AUTO_ALPHA * (noiseDb - w.noise);
    if (w.base == null || Math.abs(w.noise - w.base) >= AUTO_STEP) w.base = Math.round(w.noise);
  }
  // autoLevels: the automatic levels of a band ({wf: {minDb, maxDb}, spec: {referenceDb, rangeDb}}), or null before its first floor.
  function autoLevels(key) {
    var w = S.wins[key];
    if (!w || w.base == null) return null;
    var top = Math.round((w.base + SPEC_ABOVE) / 5) * 5;
    return { wf: { minDb: w.base - AUTO_BELOW, maxDb: w.base + AUTO_ABOVE }, spec: { referenceDb: Math.min(20, Math.max(-60, top)), rangeDb: SPEC_RANGE } };
  }
  // rangeOf: the colours a band is painted with: the manual range, or the band's automatic one (the default before its first floor).
  function rangeOf(w) {
    if (S.levelCtl || !w) return S.range;
    var a = autoLevels(w.key);
    return a ? a.wf : S.range;
  }

  // advance keeps every band that the dongle has left scrolling at its own pace: the rows that are due are the last row pushed, at full
  // brightness (flagged `held` only so that tests and the history can tell them from real rows). The next real frame follows them.
  function advance() {
    var now = nowMs(), keys = Object.keys(S.wins);
    for (var k = 0; k < keys.length; k++) {
      var w = S.wins[keys[k]];
      if (!isHeld(w, now)) continue;
      var iv = rowMs(w), n = Math.floor((now - w.rowAt) / iv);
      if (n < 1) continue;
      if (!w.heldRow) w.heldRow = { bins: w.lastRow.bins, centreHz: w.lastRow.centreHz, spanHz: w.lastRow.spanHz, floorDb: w.lastRow.floorDb, stepDb: w.lastRow.stepDb, held: true };
      for (var i = Math.min(n, MAX_LIVE_ROWS); i > 0; i--) w.hist.push(w.heldRow);
      w.rowAt = n > MAX_LIVE_ROWS ? now : w.rowAt + n * iv;
    }
  }
  function clear() {
    S.wins = {};
    S.liveKey = "";
  }

  // ageText: "1.5 s ago" under 10 s, "42 s ago" under two minutes, then minutes (decimal comma outside English).
  function ageText(ms) {
    var s = ms / 1000;
    if (s < 10) {
      var v = s.toFixed(1);
      return AB.t("panel.ago_s", { s: AB.i18n && AB.i18n.lang && AB.i18n.lang() !== "en" ? v.replace(".", ",") : v });
    }
    if (s < 120) return AB.t("panel.ago_s", { s: Math.round(s) });
    return AB.t("panel.ago_min", { m: Math.round(s / 60) });
  }
  // indicator updates a panel's state object {live, text, at} and returns it. Live (frames within LIVE_GRACE_MS, so a scan that revisits
  // every band several times a second shows them all live, without flicker): no text. Away: the text is written when the band is
  // left and then refreshed at most once per second, so it never flickers. st.changed tells the caller whether to touch the page.
  function indicator(st, key, now) {
    var w = S.wins[key], age = w && w.last ? now - w.at : -1, live = age >= 0 && age < LIVE_GRACE_MS;
    var was = st.live, text = st.text || "";
    if (age < 0) { live = false; text = ""; st.at = now; }
    else if (live) { text = ""; st.at = now; }
    else if (was !== false || now - st.at >= 1000) { text = ageText(age); st.at = now; }
    st.changed = was !== live || text !== (st.text || "");
    st.live = live;
    st.text = text;
    return st;
  }

  /* ---------- the painter: one per panel ---------- */
  function fit(c, dpr) {
    var w = Math.round(c.clientWidth * dpr), h = Math.round(c.clientHeight * dpr);
    if (c.width !== w || c.height !== h) { c.width = w; c.height = h; return true; }
    return false;
  }

  function fillBlank(ctx, W, H) {
    ctx.fillStyle = "#070b16";
    ctx.fillRect(0, 0, W, H);
  }

  function Painter(c, bandEl) {
    this.el = c;
    this.ctx = c.getContext("2d");
    this.bandEl = bandEl || null;
    this.hist = EMPTY;
    this.key = "";
    this.blankKey = "";
    this.bandKey = "off";
    this.painted = 0;
    this.dpr = 1;
    this.perPx = 1;
    this.cols = new Uint32Array(0);
  }
  // show makes the painter draw the history of one band (null: nothing yet).
  Painter.prototype.show = function (w) {
    this.w = w || null;
    if ((w ? w.hist : EMPTY) === this.hist) return;
    this.hist = w ? w.hist : EMPTY;
    this.key = "";
    this.blankKey = "";
    this.painted = this.hist.pushed;
  };

  // repaint draws every visible row from the history (after a change of size, window, palette, range or geometry).
  Painter.prototype.repaint = function (W, H, dpr, win) {
    var img = this.ctx.createImageData(W, H), u32 = new Uint32Array(img.data.buffer);
    var bg = pack(BG_RGB[0], BG_RGB[1], BG_RGB[2]);
    if (this.cols.length < W) this.cols = new Uint32Array(W);
    var cols = this.cols, last = -1, row;
    for (var y = 0; y < H; y++) {
      var age = Math.floor(y / dpr);
      if (age !== last) {
        last = age;
        row = this.hist.at(age);
        if (row) this.perPx = rowColors(row, win, W, S.table, rangeOf(this.w), cols);
      }
      var o = y * W, x;
      if (row) for (x = 0; x < W; x++) u32[o + x] = cols[x];
      else for (x = 0; x < W; x++) u32[o + x] = bg;
    }
    this.ctx.putImageData(img, 0, 0);
  };

  // scrollIn adds the newest row the way the design does: the image moves down by `dpr` pixels (a copy of the canvas
  // onto itself) and round(dpr) lines are painted at the top.
  Painter.prototype.scrollIn = function (W, H, dpr, win, row) {
    if (this.cols.length < W) this.cols = new Uint32Array(W);
    var cols = this.cols, lines = Math.max(1, Math.round(dpr)), ctx = this.ctx;
    this.perPx = rowColors(row, win, W, S.table, rangeOf(this.w), cols);
    ctx.drawImage(this.el, 0, 0, W, H - dpr, 0, dpr, W, H - dpr);
    var img = ctx.createImageData(W, lines), u32 = new Uint32Array(img.data.buffer);
    for (var r = 0; r < lines; r++) u32.set(cols.subarray(0, W), r * W);
    ctx.putImageData(img, 0, 0);
  };

  // draw paints what is new (or everything after a size, window, palette, range or band change); win is the frequency window the
  // spectrum above shares.
  Painter.prototype.draw = function (win) {
    var c = this.el;
    if (!c || !c.clientWidth) return;
    var dpr = Math.min(g.devicePixelRatio || 1, 2), ctx = this.ctx;
    var resized = fit(c, dpr), W = c.width, H = c.height;
    this.dpr = dpr;
    if (!win || !this.hist.len) {
      var bk = [W, H, this.hist.generation].join("|");
      if (resized || this.blankKey !== bk) { fillBlank(ctx, W, H); this.blankKey = bk; this.key = ""; this.painted = this.hist.pushed; }
      return;
    }
    this.blankKey = "";
    var r = rangeOf(this.w), key = [W, H, dpr, win.startHz, win.endHz, S.palette, r.minDb, r.maxDb, this.hist.generation].join("|");
    var fresh = this.hist.pushed - this.painted;
    if (key !== this.key || resized || fresh > MAX_LIVE_ROWS || fresh < 0) {
      this.repaint(W, H, dpr, win);
      this.key = key;
    } else {
      for (var a = fresh - 1; a >= 0; a--) this.scrollIn(W, H, dpr, win, this.hist.at(a));
    }
    this.painted = this.hist.pushed;
  };

  // levelAt: the block under the pointer, as dBFS (the maximum of its bins), or null when no row is there.
  Painter.prototype.levelAt = function (hz, clientY) {
    var c = this.el;
    if (!c) return null;
    var r = c.getBoundingClientRect();
    if (!r.height) return null;
    var age = Math.floor((clientY - r.top) / r.height * c.height / this.dpr), row = this.hist.at(age);
    if (!row) return null;
    var n = row.bins.length, bw = row.spanHz / n, half = Math.max(0, (this.perPx - 1) / 2);
    var f = (hz - (row.centreHz - row.spanHz / 2)) / bw;
    if (f < 0 || f >= n) return null;
    var lo = Math.max(0, Math.floor(f - half)), hi = Math.min(n, Math.floor(f + half) + 1), m = row.bins[lo];
    for (var i = lo + 1; i < hi; i++) if (row.bins[i] > m) m = row.bins[i];
    return row.floorDb + m * row.stepDb;
  };

  function setPalette(name) {
    if (NAMES.indexOf(name) < 0) name = "receiver";
    S.palette = name;
    S.table = colorTable(name);
    AB.lsSet("ab-wf-palette", name);
  }
  // setRange sets the manual range (the sliders); quiet = loaded from the configuration, nothing to save.
  function setRange(minDb, maxDb, quiet) {
    if (!(maxDb - minDb >= 10) || !isFinite(minDb) || !isFinite(maxDb)) return false;
    S.range = { minDb: minDb, maxDb: maxDb };
    announce();
    if (!quiet) levelsChanged();
    return true;
  }
  function resetRange() { return setRange(DEFAULT_RANGE.minDb, DEFAULT_RANGE.maxDb); }
  function levelsChanged() { for (var i = 0; i < S.levelHooks.length; i++) S.levelHooks[i](); }

  function announce() {
    var ev = null;
    try { ev = new g.CustomEvent("ab:wf-level", { detail: { on: S.levelCtl, minDb: S.range.minDb, maxDb: S.range.maxDb } }); } catch (e) { /* no CustomEvent */ }
    if (ev && d.dispatchEvent) d.dispatchEvent(ev);
  }
  // setLevelControl: manual levels (the sliders) or automatic; quiet = loaded from the configuration, nothing to save.
  function setLevelControl(on, quiet) {
    S.levelCtl = !!on;
    announce();
    if (!quiet) levelsChanged();
  }
  function setBands(on) {
    S.bands = !!on;
    AB.lsSet("ab-wf-bands", S.bands ? "1" : "0");
  }

  // Channel bands over the waterfall: the spectrum's own look (green while the channel is open, teal while idle) plus a thin
  // line at each edge, because the fill alone disappears into a bright waterfall. Called by the spectrum's draw loop with the
  // channels it already keeps; drawn again only when the size, the window or the channels changed.
  var BAND_OPEN = "rgba(34,197,94,.28)", BAND_IDLE = "rgba(61,176,191,.16)";
  var EDGE_OPEN = "rgba(126,240,166,.75)", EDGE_IDLE = "rgba(127,227,238,.6)";
  var TXT_OPEN = "#7ef0a6", TXT_IDLE = "#7fe3ee";
  Painter.prototype.drawBands = function (markers, win, version) {
    var c = this.bandEl;
    if (!c) return;
    var on = S.bands && !!win && markers.length > 0;
    if (on && !c.clientWidth) return;
    var dpr = Math.min(g.devicePixelRatio || 1, 2);
    var key = on ? [c.clientWidth, c.clientHeight, dpr, win.startHz, win.endHz, version].join("|") : "off";
    if (key === this.bandKey) return;
    this.bandKey = key;
    var ctx = c.getContext("2d");
    if (on) fit(c, dpr);
    ctx.clearRect(0, 0, c.width, c.height);
    if (!on) return;
    var W = c.width, H = c.height, k = W / (win.endHz - win.startHz);
    ctx.font = (10 * dpr) + "px Inter,sans-serif";
    ctx.lineJoin = "round";
    for (var i = 0; i < markers.length; i++) {
      var m = markers[i], x0 = (m.hz - m.half - win.startHz) * k, x1 = (m.hz + m.half - win.startHz) * k;
      if (x1 < 0 || x0 > W) continue;
      var w = Math.max(2, x1 - x0);
      ctx.fillStyle = m.open ? BAND_OPEN : BAND_IDLE;
      ctx.fillRect(x0, 0, w, H);
      ctx.fillStyle = m.open ? EDGE_OPEN : EDGE_IDLE;
      ctx.fillRect(x0, 0, dpr, H);
      ctx.fillRect(x0 + w - dpr, 0, dpr, H);
      ctx.lineWidth = 3 * dpr;
      ctx.strokeStyle = "rgba(7,11,22,.85)";
      ctx.strokeText(m.name, x0 + 2 * dpr, 12 * dpr);
      ctx.fillStyle = m.open ? TXT_OPEN : TXT_IDLE;
      ctx.fillText(m.name, x0 + 2 * dpr, 12 * dpr);
    }
  };

  function init() {
    if (!AB.spectrum) return;
    S.bands = AB.lsGet("ab-wf-bands") === "1";
    var saved = AB.lsGet("ab-wf-palette");
    if (saved && NAMES.indexOf(saved) >= 0) setPalette(saved);
    AB.spectrum.onFrame(push);
    AB.spectrum.onReset(clear);
  }

  AB.waterfall = {
    History: History, Painter: Painter, colorTable: colorTable, colorIndex: colorIndex, rowColors: rowColors, PALETTES: NAMES,
    setPalette: setPalette, palette: function () { return S.palette; }, setRange: setRange, resetRange: resetRange, clear: clear,
    range: function () { return { minDb: S.range.minDb, maxDb: S.range.maxDb }; }, DEFAULT_RANGE: DEFAULT_RANGE,
    setBands: setBands, bands: function () { return S.bands; },
    setLevelControl: setLevelControl, levelControl: function () { return S.levelCtl; }, autoLevels: autoLevels,
    onLevels: function (fn) { S.levelHooks.push(fn); },
    windows: windows, band: band, keyOf: keyOf, ageMs: ageMs, current: current, hold: hold, advance: advance, indicator: indicator,
    setScanning: setScanning, scanning: function () { return S.scanning; },
    now: nowMs, setClock: function (fn) { S.clock = fn; }, MAX_WINS: MAX_WINS, FADE_ROWS: FADE_ROWS
  };

  // spectrum.js runs its init before this file loads (script order), so the hooks can be registered right away
  if (d.readyState === "loading") d.addEventListener("DOMContentLoaded", init);
  else init();
})(window);
