/* Plot kit: the spectrum. The page that uses it is the host: what it must provide is listed in docs/en/plotkit.md.
 *
 * Mechanics ported from SatWebReceiver (frame decoder, two stacked canvases redrawn only when something changed,
 * 1/2/5 x 10^n axes, trace smoothing presets, draggable level scale, peak hold, shared PlotView).
 *
 * Layers (per panel): .bp-spec is the axes layer (background, grid, labels: redrawn on size, scale, window or language change),
 * .bp-trace is the trace layer over it (channel bands, trace, peak hold: redrawn when the data moves).
 *
 * One PANEL per scan band: spectrum + waterfall of one window, drawn from that band's frames only (the frame carries its centre and
 * span, AB.waterfall keeps the history per band). A fixed dongle has one panel. The spectrum always shows the last real trace of the band at
 * normal brightness and glides to the next one (TraceSmoother); the panel header says "live" or "N s ago".
 *
 * ONE BAND AT A TIME. Only the selected panel is shown and drawn, as tall as the screen allows (layout: the spectrum about a third,
 * the waterfall the rest); the other bands keep their history and wait in the tabs above (#bandTabs: name, a dot while the dongle
 * is on the band, a green dot while one of its channels talks). "Follow" (on by default, remembered per browser as ab-follow)
 * moves to a band where somebody talks, and nothing else: it never leaves a band whose channel is open or talked within
 * FOLLOW_MIN_MS, and never switches twice within FOLLOW_MIN_MS, so a busy scan cannot make the picture jump back and forth. Choosing a tab turns Follow off.
 *   AB.spectrum.select(key) / selected() / setFollow(on) / follow()
 *
 *   AB.spectrum.onClick(fn)   fn({hz, dev, marker}) when a plot is clicked (information only; marker: the channel under the click)
 *   AB.spectrum.view          the PlotView shared by every panel
 *   AB.spectrum.onFrame(fn)   fn(frame) for every decoded frame (latest values; the waterfall feeds on it)
 *   AB.spectrum.onReset(fn)   fn() when the data of the plots restarts (another device): the waterfall clears itself
 *   AB.spectrum.poolFactor()  bins per drawn point (1: one per device pixel; the waterfall draws one column per device pixel too)
 *   AB.spectrum.feed(buf)     a binary ws/spectrum frame (what the socket does); panels()/syncPanels()/step(ts): the panels and the draw loop (tests)
 *
 * Pointer: a left click or tap shows information (frequency, level, the channel there) and never changes anything. A right click
 * (mouse only) opens a menu with the entries the host gives (AB.plotHost.menu, for example "Add channel at ..."); with a touch
 * pointer (pointer: coarse) there is no menu at all.
 *
 * Levels: automatic by default, the scale follows the band's noise floor (AB.waterfall.autoLevels: top = floor + 80 dB, 100 dB tall,
 * moving only by whole steps). With "Manual levels" (Settings > Waterfall) the scale is the operator's: the sliders beside the
 * plots, the strip at the left and the keys below set it, and it is saved in the configuration (display, AB.levels in levels.js).
 *   AB.spectrum.setLevels(manual, {referenceDb, rangeDb})  from the configuration (nothing is saved back)
 *   AB.spectrum.setScale({referenceDb, rangeDb})            the manual scale (the sliders); ignored in automatic mode
 *   AB.spectrum.scale() / manual() / onLevels(fn)           the manual scale, the mode, fn() after a change made here
 *
 * Keyboard (focus the level scale, the strip at the left of the plot), manual levels only: Up/Down move the top level,
 * PageUp/PageDown change the range, Home resets the scale; P toggles peak hold (also the "Peak hold" button of the bar).
 * Advanced mode: dragging the edge of a channel band changes that channel's filter width (AB.plotHost.saveWidth).
 */
(function (g) {
  "use strict";
  var AB = (g.AB = g.AB || {});
  var d = g.document;

  /* ---------- the design's look (literal) ---------- */
  var BG = "#070b16", GRID = "#1b2438", LABEL = "#8ea0c4", TRACE = "#eef3ff";
  var FILL_TOP = "rgba(80,140,255,.45)", FILL_BOTTOM = "rgba(80,140,255,0)";
  var BAND_OPEN = "rgba(34,197,94,.28)", BAND_IDLE = "rgba(61,176,191,.16)";
  var BAND_TXT_OPEN = "#7ef0a6", BAND_TXT_IDLE = "#7fe3ee";
  var PEAK = "#ff6b5a";
  var MARKER_HALF_HZ = 4000;       // the design draws every channel 8 kHz wide
  var DEFAULT_SCALE = { referenceDb: -15, rangeDb: 90 }; // the design maps -105 .. -15 dB onto the plot
  var REFERENCE_LIMITS = { min: -60, max: 20 }, RANGE_LIMITS = { min: 20, max: 140 };
  var STRIP_PX = 46;               // the level scale: the labelled strip at the left of the plot
  var FPS = 15;                    // the design draws at 15 Hz
  var EDGE_PX = 4, MIN_BW = 2000, MAX_BW = 100000; // band-edge grab distance (css px), filter width limits (Hz)
  var FOLLOW_MIN_MS = 10000;       // Follow: at least this long between two automatic band changes
  var WF_DEFAULT_PX = 280, WF_MIN_PX = 80, WF_MAX_PX = 1400; // default / limits of the waterfall's height
  var CHROME_PX = 240, CHROME_PHONE_PX = 200; // what the page keeps above and below the plots (header, bars, tabs, controls)

  /* ---------- frame decoder ---------- */
  var HEADER = 40;

  // decodeFrame returns null for anything that is not a version 1 spectrum frame whose length matches its bin
  // count: a damaged frame is dropped, never drawn.
  function decodeFrame(buf) {
    if (!buf || buf.byteLength < HEADER) return null;
    var v = new DataView(buf);
    if (v.getUint8(0) !== 1 || v.getUint8(1) !== 1) return null;
    var bins = v.getUint32(24, true);
    if (bins === 0 || buf.byteLength !== HEADER + bins) return null;
    var centreHz = v.getFloat64(8, true), spanHz = v.getFloat64(16, true), stepDb = v.getFloat32(32, true);
    if (!isFinite(centreHz) || !isFinite(spanHz) || spanHz <= 0 || !(stepDb > 0)) return null;
    return {
      devIdx: v.getUint16(2, true), seq: v.getUint32(4, true), centreHz: centreHz, spanHz: spanHz,
      floorDb: v.getFloat32(28, true), stepDb: stepDb, noiseDb: v.getFloat32(36, true),
      bins: new Uint8Array(buf, HEADER, bins)
    };
  }

  /* ---------- trace smoothing (presets of SatWebReceiver spectrumSmoothing.ts) ---------- */
  var PRESETS = { light: { attackMs: 40, decayMs: 200 }, medium: { attackMs: 80, decayMs: 500 },
    strong: { attackMs: 150, decayMs: 1200 } };

  // TraceSmoother keeps the target (levels of the latest frame, dBFS) and the levels drawn: each bin moves toward
  // its target with a short time constant when it rises (attack) and a longer one when it falls (decay). A frame of
  // another geometry (bins, centre, span) replaces the trace at once, so a retune never sweeps across the plot.
  function TraceSmoother() { this.reset(); }
  TraceSmoother.prototype.reset = function () {
    this.target = new Float32Array(0);
    this.levels = new Float32Array(0);
    this.ready = false;
    this.settled = true;
    this.centreHz = 0;
    this.spanHz = 0;
    this.frame = null;
    this.version = 0;
  };
  TraceSmoother.prototype.setFrame = function (f) {
    if (f === this.frame) return;
    var n = f.bins.length;
    var reshaped = n !== this.target.length || f.centreHz !== this.centreHz || f.spanHz !== this.spanHz;
    if (n !== this.target.length) {
      this.target = new Float32Array(n);
      this.levels = new Float32Array(n);
    }
    for (var i = 0; i < n; i++) this.target[i] = f.floorDb + f.bins[i] * f.stepDb;
    if (reshaped || !this.ready) this.levels.set(this.target);
    this.frame = f;
    this.ready = true;
    this.centreHz = f.centreHz;
    this.spanHz = f.spanHz;
    this.settled = reshaped;
    this.version++;
  };
  // step moves the drawn levels toward the target for elapsedMs; false when nothing moved.
  TraceSmoother.prototype.step = function (elapsedMs, sm) {
    if (this.settled || !this.ready) return false;
    var el = Math.max(0, elapsedMs);
    var attack = sm.attackMs <= 0 ? 1 : 1 - Math.exp(-el / sm.attackMs);
    var decay = sm.decayMs <= 0 ? 1 : 1 - Math.exp(-el / sm.decayMs);
    var moving = false, t = this.target, L = this.levels;
    for (var i = 0; i < L.length; i++) {
      var diff = t[i] - L[i];
      if (Math.abs(diff) <= 0.01) { L[i] = t[i]; continue; }
      L[i] += diff * (diff > 0 ? attack : decay);
      moving = true;
    }
    this.settled = !moving;
    this.version++;
    return true;
  };

  /* ---------- peak hold (SatWebReceiver peakHold.ts) ---------- */
  // PeakHold keeps the maximum level per bin since the last reset; a change of geometry resets it.
  function PeakHold() { this.on = false; this.reset(); }
  PeakHold.prototype.reset = function () {
    this.levels = new Float32Array(0);
    this.centreHz = NaN;
    this.spanHz = NaN;
    this.version = (this.version || 0) + 1;
  };
  PeakHold.prototype.update = function (f) {
    var n = f.bins.length;
    if (this.levels.length !== n || this.centreHz !== f.centreHz || this.spanHz !== f.spanHz) {
      this.reset();
      this.levels = new Float32Array(n).fill(-Infinity);
      this.centreHz = f.centreHz;
      this.spanHz = f.spanHz;
    }
    for (var i = 0; i < n; i++) {
      var v = f.floorDb + f.bins[i] * f.stepDb;
      if (v > this.levels[i]) this.levels[i] = v;
    }
    this.version++;
  };

  /* ---------- axes: 1/2/5 x 10^n ---------- */
  // niceStep is the step (1, 2 or 5 times a power of ten) that gives about `target` intervals over `range`.
  function niceStep(range, target) {
    var raw = range / Math.max(1, target);
    var mag = Math.pow(10, Math.floor(Math.log(raw) / Math.LN10));
    var fr = raw / mag;
    return (fr < 1.5 ? 1 : fr < 3.5 ? 2 : fr < 7.5 ? 5 : 10) * mag;
  }
  // ticks are the multiples of a nice step inside [from, to], ascending.
  function ticks(from, to, target) {
    if (!(to > from)) return [];
    var step = niceStep(to - from, target);
    var out = [];
    for (var v = Math.ceil(from / step - 1e-9) * step; v <= to + step * 1e-9 && out.length < 100; v += step) {
      out.push(Math.abs(v) < step * 1e-9 ? 0 : v);
    }
    return out;
  }
  function decimalsOf(stepHz) {
    var m = stepHz / 1e6, k = 0;
    while (k < 6 && Math.abs(m * Math.pow(10, k) - Math.round(m * Math.pow(10, k))) > 1e-6) k++;
    return k;
  }
  // fmtNum writes a number with the decimal separator of the interface language (comma in pt and es).
  function fmtNum(v, digits) {
    var s = v.toFixed(digits);
    var l = AB.i18n && AB.i18n.lang ? AB.i18n.lang() : "en";
    return l === "en" ? s : s.replace(".", ",");
  }
  function fmtMHz(hz, digits) { return fmtNum(hz / 1e6, digits == null ? 3 : digits); }

  /* ---------- drawing (device pixels, as the design does) ---------- */
  // drawAxes: background, horizontal level grid with "-100 dB" labels, vertical frequency grid with MHz labels.
  function drawAxes(ctx, W, H, dpr, scale, win, cssW, cssH) {
    ctx.fillStyle = BG;
    ctx.fillRect(0, 0, W, H);
    ctx.strokeStyle = GRID;
    ctx.lineWidth = 1;
    ctx.fillStyle = LABEL;
    ctx.font = (10 * dpr) + "px Inter,sans-serif";
    var lo = scale.referenceDb - scale.rangeDb, db, y, x, i;
    var lv = ticks(lo, scale.referenceDb, Math.max(2, Math.floor(cssH / 40)));
    for (i = 0; i < lv.length; i++) {
      db = lv[i];
      y = H * (scale.referenceDb - db) / scale.rangeDb;
      ctx.beginPath(); ctx.moveTo(0, y); ctx.lineTo(W, y); ctx.stroke();
      ctx.fillText(fmtNum(db, 0) + " dB", 4 * dpr, y - 3 * dpr);
    }
    if (!win) return;
    var target = Math.max(2, Math.floor(cssW / 115));
    var step = niceStep(win.endHz - win.startHz, target), dec = decimalsOf(step);
    var fs = ticks(win.startHz, win.endHz, target);
    for (i = 0; i < fs.length; i++) {
      x = (fs[i] - win.startHz) / (win.endHz - win.startHz) * W;
      ctx.beginPath(); ctx.moveTo(x, 0); ctx.lineTo(x, H); ctx.stroke();
      ctx.fillText(fmtMHz(fs[i], dec), x + 3 * dpr, H - 4 * dpr);
    }
  }

  // poolFactor is how many frame bins make one drawn point: one point per DEVICE pixel (the page asks the server for a frame about as wide as
  // the canvas in device pixels, so this is 1 and the trace has full resolution). Only a frame much wider than the canvas (zoomed out on a
  // wide frame) is pooled, each point being the MAXIMUM of its bins (never the mean), so a narrow carrier keeps its full height.
  function poolFactor(binsInView, devW) {
    return Math.max(1, Math.floor(binsInView / Math.max(1, devW)));
  }

  // tracePath walks the trace: bin i sits at centre + (i - n/2)·span/n, so the first bin is at the left
  // edge of the span. Groups of `pool` bins are drawn as one point at the group's centre (its maximum); the first and
  // last points are carried to the edges of the span, as the design's trace runs edge to edge.
  function tracePath(ctx, levels, f, win, scale, W, H, pool) {
    var n = levels.length, k = W / (win.endHz - win.startHz), left = f.centreHz - f.spanHz / 2, bw = f.spanHz / n;
    var s = H / scale.rangeDb, x0 = (left - win.startHz) * k, xe = (left + f.spanHz - win.startHz) * k;
    var first = true, y = 0, i, j, end, m;
    ctx.beginPath();
    for (j = 0; j < n; j += pool) {
      end = Math.min(n, j + pool);
      m = levels[j];
      for (i = j + 1; i < end; i++) if (levels[i] > m) m = levels[i];
      y = (scale.referenceDb - m) * s;
      if (first) { ctx.moveTo(x0, y); first = false; }
      ctx.lineTo((left + (j + end) / 2 * bw - win.startHz) * k, y);
    }
    ctx.lineTo(xe, y);
    return { x0: x0, x1: xe };
  }

  // drawTrace: channel bands (+ names), then the trace as the design does: stroke, close to the bottom, gradient fill.
  function drawTrace(ctx, W, H, dpr, st) {
    ctx.clearRect(0, 0, W, H);
    var win = st.win, scale = st.scale;
    if (!win) return;
    ctx.font = (10 * dpr) + "px Inter,sans-serif";
    var k = W / (win.endHz - win.startHz), i;
    for (i = 0; i < st.markers.length; i++) {
      var m = st.markers[i];
      var x0 = (m.hz - m.half - win.startHz) * k, x1 = (m.hz + m.half - win.startHz) * k;
      if (x1 < 0 || x0 > W) continue;
      ctx.fillStyle = m.open ? BAND_OPEN : BAND_IDLE;
      ctx.fillRect(x0, 0, Math.max(2, x1 - x0), H);
      ctx.fillStyle = m.open ? BAND_TXT_OPEN : BAND_TXT_IDLE;
      ctx.fillText(m.name, x0 + 2 * dpr, 12 * dpr);
    }
    if (st.levels && st.levels.length) {
      var ext = tracePath(ctx, st.levels, st.frame, win, scale, W, H, st.pool);
      var grad = ctx.createLinearGradient(0, 0, 0, H);
      grad.addColorStop(0, FILL_TOP);
      grad.addColorStop(1, FILL_BOTTOM);
      ctx.strokeStyle = TRACE;
      ctx.lineWidth = 1.2 * dpr;
      ctx.stroke();
      ctx.lineTo(ext.x1, H);
      ctx.lineTo(ext.x0, H);
      ctx.closePath();
      ctx.fillStyle = grad;
      ctx.fill();
    }
    if (st.peak && st.peak.levels.length && st.peakFrame) {
      tracePath(ctx, st.peak.levels, st.peakFrame, win, scale, W, H, st.pool);
      ctx.strokeStyle = PEAK;
      ctx.lineWidth = 1 * dpr;
      ctx.stroke();
    }
    if (st.message) {
      ctx.fillStyle = LABEL;
      ctx.font = (12 * dpr) + "px Inter,sans-serif";
      ctx.textAlign = "center";
      ctx.fillText(st.message, W / 2, H / 2);
      ctx.textAlign = "start";
    }
  }

  /* ---------- the view ---------- */
  // One PANEL per scan band: a spectrum + waterfall pair with its own smoother, peak hold and painter. The frame of a band goes to
  // its panel (the waterfall's data half keeps the history per band, a panel draws the band it was made for). A fixed dongle has one band, so
  // one panel without a header: the look of the design. Level scale, zoom, smoothing and peak hold are shared by every panel.
  var S = {
    panelsEl: null, tpl: null, panels: [], psig: "", dev: null, ws: null, wsDev: null, retry: 0, delay: 1000,
    view: null, scale: { referenceDb: DEFAULT_SCALE.referenceDb, rangeDb: DEFAULT_SCALE.rangeDb },
    smoothing: PRESETS.medium, smoothingName: "medium", peakOn: false, raf: 0, last: 0,
    channels: [], channelSig: "", channelsAt: 0, open: {}, markersVersion: 0, statusDevs: {},
    clickHooks: [], frameHooks: [], resetHooks: [], levelHooks: [], heightHooks: [], wfUser: 0, manual: false, sel: "", follow: true, switchedAt: -1e12, selTalkAt: -1e12, tabsEl: null, tsig: null, wantWidth: 0, edge: null, collapsed: {}, layoutKey: "", pinTimer: 0, pinned: false
  };

  function $(id) { return d.getElementById(id); }
  // host is what the page gives the plots (docs/en/plotkit.md); read at the moment of use, so the load order does not matter.
  function host() { return AB.plotHost; }
  function q(root, sel) { return root.querySelector(sel); }
  // touchOnly: the primary pointer is a finger (tablet, phone): there is no right click, so nothing is added from the spectrum.
  function touchOnly() { return !!(g.matchMedia && g.matchMedia("(pointer: coarse)").matches); }
  function phone() { return !!(g.matchMedia && g.matchMedia("(max-width:560px)").matches); }

  function clampScale(sc) {
    var r = isFinite(sc.referenceDb) ? sc.referenceDb : DEFAULT_SCALE.referenceDb;
    var g2 = isFinite(sc.rangeDb) ? sc.rangeDb : DEFAULT_SCALE.rangeDb;
    return { referenceDb: Math.round(Math.min(REFERENCE_LIMITS.max, Math.max(REFERENCE_LIMITS.min, r))),
      rangeDb: Math.round(Math.min(RANGE_LIMITS.max, Math.max(RANGE_LIMITS.min, g2))) };
  }
  // setScale changes the manual scale (sliders, strip, keys); in automatic mode the scale is the band's and this does nothing.
  // quiet = loaded from the configuration, nothing to save.
  function setScale(sc, quiet) {
    if (!S.manual && !quiet) return;
    S.scale = clampScale(sc);
    if (S.view) S.view.version++;
    updateSlider();
    announceLevels();
    if (!quiet) for (var i = 0; i < S.levelHooks.length; i++) S.levelHooks[i]();
  }
  function setLevels(manual, sc) {
    S.manual = !!manual;
    if (sc) setScale(sc, true);
    else { if (S.view) S.view.version++; announceLevels(); }
  }
  function announceLevels() {
    paintAllLevels();
    var ev = null;
    try { ev = new g.CustomEvent("ab:spec-level", { detail: { manual: S.manual, referenceDb: S.scale.referenceDb, rangeDb: S.scale.rangeDb } }); } catch (e) { /* no CustomEvent */ }
    if (ev && d.dispatchEvent) d.dispatchEvent(ev);
  }
  // scaleOf: the scale a panel is drawn with: the manual one, or its band's automatic one (the default until the band has a floor).
  function scaleOf(P) {
    if (S.manual || !AB.waterfall || !AB.waterfall.autoLevels) return S.scale;
    var a = P.key ? AB.waterfall.autoLevels(P.key) : null;
    return a ? a.spec : S.scale;
  }
  function updateSlider() {
    var text = AB.t("spec.level_text", { top: S.scale.referenceDb, range: S.scale.rangeDb });
    S.panels.forEach(function (P) {
      P.level.setAttribute("aria-valuenow", String(S.scale.referenceDb));
      P.level.setAttribute("aria-valuetext", text);
    });
  }

  /* ----- channels (bands) ----- */
  function markerOf(c) {
    var half = c.advanced && c.advanced.bandwidth_hz ? c.advanced.bandwidth_hz / 2 : MARKER_HALF_HZ;
    if (S.edge && S.edge.id === c.id) half = S.edge.half;
    return { id: c.id, name: c.label || c.id, hz: c.freq_hz, half: half, dev: c.live && c.live.device || "",
      open: !!S.open[c.id] };
  }
  function loadChannels() {
    S.channelsAt = Date.now();
    return host().loadMarkers().then(function (items) {
      S.channels = (items || []).map(function (c) {
        return { id: c.id, label: c.label, freq_hz: c.freq_hz, advanced: c.advanced, live: c.live, raw: c };
      });
      S.markersVersion++;
    }, function () { /* the next status poll retries */ });
  }
  function visibleMarkers(full) {
    var out = [];
    if (!full) return out;
    for (var i = 0; i < S.channels.length; i++) {
      var m = markerOf(S.channels[i]);
      if (m.dev && S.dev && m.dev !== S.dev) continue;
      if (m.hz < full.startHz || m.hz > full.endHz) continue;
      out.push(m);
    }
    return out;
  }
  function onEvent(f) {
    var changed = false, id;
    if (f.t === "lvl" && f.dev === S.dev && f.ch) {
      for (id in f.ch) {
        var o = f.ch[id][2] === 1;
        if (!!S.open[id] !== o) { S.open[id] = o; changed = true; }
      }
    } else if (f.t === "sq" && f.ch) {
      if (!!S.open[f.ch] !== !!f.open) { S.open[f.ch] = !!f.open; changed = true; }
    } else if (f.t === "plan") {
      S.channelsAt = 0;
    } else if (f.t === "closed") {
      S.open = {};
      changed = true;
    }
    if (changed) S.markersVersion++;
  }

  /* ----- sockets ----- */
  // active: the host shows the plots to somebody who may see them, in a visible page; the socket also needs a device.
  function active() {
    return !!(host() && host().active() && !d.hidden);
  }
  function wanted() { return !!S.dev && active(); }
  function wsWidth() {
    // the width of the canvas in DEVICE pixels (x zoom): about one bin per pixel, from the engine's wide FFT (16384 bins at 2.048 Msps)
    var w = ((S.panels[0] && S.panels[0].axes.clientWidth) || S.panelsEl.clientWidth) * Math.min(g.devicePixelRatio || 1, 2) * S.view.factor;
    return Math.min(4096, Math.max(256, Math.ceil(w / 64) * 64));
  }
  function closeSocket() {
    if (S.retry) g.clearTimeout(S.retry);
    S.retry = 0;
    if (S.ws) {
      var w = S.ws;
      S.ws = S.wsDev = null;
      w.onopen = w.onclose = w.onmessage = w.onerror = null;
      try { w.close(); } catch (e) { /* already closed */ }
    }
  }
  // feed takes one binary frame of ws/spectrum: every decoded frame goes to the hooks (the waterfall stores it in the history of its own
  // band) and its panel picks it up at the next animation frame. A damaged frame is dropped.
  function feed(buf) {
    var f = decodeFrame(buf);
    if (!f) return null;
    S.delay = 1000;
    for (var i = 0; i < S.frameHooks.length; i++) S.frameHooks[i](f);
    return f;
  }
  function openSocket() {
    S.retry = 0;
    if (!wanted() || S.ws) return;
    var dev = S.dev, w = wsWidth();
    var ws = new g.WebSocket(AB.api.wsUrl("ws/spectrum?device=" + encodeURIComponent(dev) + "&width=" + w + "&fps=" + FPS));
    ws.binaryType = "arraybuffer";
    // the view may have changed size while the socket was connecting (the host sizes its frame after the page loads,
    // a phone shows the hidden spectrum): ask again for the width it has now, or the narrow first width stays for good
    ws.onopen = function () { negotiate(); };
    S.ws = ws;
    S.wsDev = dev;
    S.wantWidth = w;
    ws.onmessage = function (e) {
      if (e.data instanceof g.ArrayBuffer) feed(e.data);
    };
    ws.onclose = function () {
      S.ws = S.wsDev = null;
      if (wanted() && !S.retry) {
        S.retry = g.setTimeout(openSocket, S.delay);
        S.delay = Math.min(S.delay * 2, 10000);
      }
    };
    ws.onerror = function () { /* onclose follows */ };
  }
  // sync opens or closes the socket (and the draw loop) after a tab, visibility, session or device change.
  function sync() {
    if (!active()) {
      closeSocket();
      stopLoop();
      unpin();
      closeMenu();
      return;
    }
    startLoop();
    if (!S.dev) { closeSocket(); return; }
    if (S.ws && S.wsDev !== S.dev) closeSocket();
    if (!S.ws && !S.retry) openSocket();
  }
  // retune tells the server the width this view needs (zoom, window resize).
  function negotiate() {
    if (!S.ws || S.ws.readyState !== 1) return;
    var w = wsWidth();
    if (w === S.wantWidth) return;
    S.wantWidth = w;
    S.ws.send(JSON.stringify({ fps: FPS, width: w }));
  }

  /* ----- devices ----- */
  function trimMHz(hz) {
    var s = (hz / 1e6).toFixed(3).replace(/0+$/, "").replace(/\.$/, "");
    return AB.i18n && AB.i18n.lang && AB.i18n.lang() !== "en" ? s.replace(".", ",") : s;
  }
  function renderDevices(devs) {
    var seg = $("devSeg"), ids = devs.map(function (x) { return x.id; }).join("|");
    S.statusDevs = {};
    devs.forEach(function (x) { S.statusDevs[x.id] = x; });
    if (!S.dev || !S.statusDevs[S.dev]) {
      var saved = AB.lsGet("ab-spec-dev");
      S.dev = S.statusDevs[saved] ? saved : (devs.filter(function (x) { return x.state === "running"; })[0] || devs[0] || {}).id || null;
      resetData();
    }
    if (seg.dataset.ids !== ids) {
      seg.dataset.ids = ids;
      seg.textContent = "";
      devs.forEach(function (x) {
        var b = d.createElement("button");
        b.type = "button";
        b.dataset.dev = x.id;
        b.addEventListener("click", function () { selectDevice(x.id); });
        seg.appendChild(b);
      });
    }
    var btns = seg.querySelectorAll("button");
    for (var i = 0; i < btns.length; i++) {
      var dv = S.statusDevs[btns[i].dataset.dev];
      btns[i].setAttribute("aria-pressed", String(dv.id === S.dev));
      var label;
      if (dv.state !== "running") label = AB.t("spec.dongle_down", { n: i + 1 });
      else if (dv.mode === "scan") label = AB.t("spec.dongle_scan", { n: i + 1 });
      else label = AB.t("spec.dongle", { n: i + 1, mhz: trimMHz(dv.centre_hz || 0) });
      if (btns[i].textContent !== label) btns[i].textContent = label;
    }
  }
  function selectDevice(id) {
    if (id === S.dev) return;
    S.dev = id;
    AB.lsSet("ab-spec-dev", id);
    resetData();
    var btns = $("devSeg").querySelectorAll("button");
    for (var i = 0; i < btns.length; i++) btns[i].setAttribute("aria-pressed", String(btns[i].dataset.dev === id));
    sync();
  }
  function resetData() {
    S.open = {};
    S.markersVersion++;
    S.view.version++;
    for (var i = 0; i < S.resetHooks.length; i++) S.resetHooks[i]();
  }
  function onStatus(s) {
    var eng = (s && s.engine) || {};
    renderDevices(eng.devices || []);
    if (AB.waterfall && AB.waterfall.setScanning) AB.waterfall.setScanning(!!(S.statusDevs[S.dev] && S.statusDevs[S.dev].mode === "scan"));
    var sig = (eng.channels || []).map(function (c) { return c.id + ":" + c.device; }).join("|");
    if (sig !== S.channelSig || Date.now() - S.channelsAt > 10000) { S.channelSig = sig; loadChannels(); }
    if (!AB.events || !AB.events.connected()) { // the events socket is down: the polled state is the fallback
      var o = {};
      (eng.channels || []).forEach(function (c) { if (c.open) o[c.id] = true; });
      var same = Object.keys(o).sort().join() === Object.keys(S.open).filter(function (k) { return S.open[k]; }).sort().join();
      if (!same) { S.open = o; S.markersVersion++; }
    }
    sync();
  }

  /* ----- panels ----- */
  // makePanel clones the template (index.html) for one band; key "" is the placeholder shown before the first frame.
  function makePanel(key) {
    var root = S.tpl.content.firstElementChild.cloneNode(true);
    if (AB.i18n && AB.i18n.apply) AB.i18n.apply(root);
    var P = { key: key, root: root, title: q(root, ".bp-title"), name: q(root, ".bp-name"), dot: q(root, ".ldot"), txt: q(root, ".bp-txt"),
      axes: q(root, ".bp-spec"), trace: q(root, ".bp-trace"), wf: q(root, ".bp-wf"), level: q(root, ".spec-level"),
      smoother: new TraceSmoother(), peak: new PeakHold(), frame: null, drawn: {}, ind: {}, collapsed: !!S.collapsed[key], label: "", lang: "" };
    P.peak.on = S.peakOn;
    P.painter = new AB.waterfall.Painter(P.wf, q(root, ".bp-bands"));
    P.title.addEventListener("click", function () { toggleCollapse(P); });
    P.level.addEventListener("keydown", levelKey);
    applyCollapsed(P);
    bindPointer(P);
    bindLevels(P);
    return P;
  }
  // bindLevels wires the panel's manual-level sliders (hidden in automatic mode): two beside the spectrum (top, range), two beside
  // the waterfall (strongest, weakest; kept at least 10 dB apart).
  function bindLevels(P) {
    var inp = function (k) { return q(P.root, 'input[data-lvl="' + k + '"]'); };
    P.lvl = { spec: q(P.root, ".lvl-spec"), wf: q(P.root, ".lvl-wf"), top: inp("top"), range: inp("range"), max: inp("max"), min: inp("min") };
    var L = P.lvl;
    L.top.addEventListener("input", function () { setScale({ referenceDb: +L.top.value, rangeDb: S.scale.rangeDb }); });
    L.range.addEventListener("input", function () { setScale({ referenceDb: S.scale.referenceDb, rangeDb: +L.range.value }); });
    L.max.addEventListener("input", function () {
      var r = AB.waterfall.range(), hi = +L.max.value;
      AB.waterfall.setRange(Math.min(r.minDb, hi - 10), hi);
    });
    L.min.addEventListener("input", function () {
      var r = AB.waterfall.range(), lo = +L.min.value;
      AB.waterfall.setRange(lo, Math.max(r.maxDb, lo + 10));
    });
    paintLevels(P);
  }
  // paintLevels shows the sliders in manual mode and puts the values in force on them.
  function paintLevels(P) {
    var L = P.lvl;
    if (!L) return;
    L.spec.hidden = L.wf.hidden = !S.manual;
    if (!S.manual) return;
    var r = AB.waterfall ? AB.waterfall.range() : { minDb: -95, maxDb: -45 };
    var set = function (el, v, txt) { if (String(el.value) !== String(v)) el.value = String(v); el.setAttribute("aria-valuetext", txt); };
    set(L.top, S.scale.referenceDb, S.scale.referenceDb + " dB");
    set(L.range, S.scale.rangeDb, S.scale.rangeDb + " dB");
    set(L.max, Math.round(r.maxDb), Math.round(r.maxDb) + " dB");
    set(L.min, Math.round(r.minDb), Math.round(r.minDb) + " dB");
  }
  function paintAllLevels() { S.panels.forEach(paintLevels); }
  function applyCollapsed(P) {
    P.root.classList.toggle("collapsed", P.collapsed);
    P.title.setAttribute("aria-expanded", String(!P.collapsed));
  }
  function toggleCollapse(P) {
    P.collapsed = !P.collapsed;
    S.collapsed[P.key] = P.collapsed;
    applyCollapsed(P);
    P.drawn = {};
    layout();
  }
  // syncPanels makes the page show one panel per band, lowest frequency first: panels are made for new bands and dropped for bands that
  // went away. Before the first frame there is one placeholder panel (it says "Waiting"). Cheap when nothing changed.
  function syncPanels() {
    var list = AB.waterfall.windows(), want = list.length ? list : [{ key: "", label: "" }];
    var single = want.length === 1 && !AB.waterfall.scanning();
    var sig = want.map(function (b) { return b.key + "=" + b.label; }).join("|") + (single ? "|1" : "");
    if (sig === S.psig) return;
    S.psig = sig;
    var byKey = {};
    S.panels.forEach(function (P) { byKey[P.key] = P; });
    var next = want.map(function (b) {
      var P = byKey[b.key] || makePanel(b.key);
      if (P.label !== b.label) { P.label = b.label; P.name.textContent = b.label; P.title.setAttribute("title", b.label); }
      P.root.classList.toggle("single", single);
      return P;
    });
    S.panels.forEach(function (P) { if (next.indexOf(P) < 0 && P.root.parentNode) P.root.parentNode.removeChild(P.root); });
    S.panels = next;
    next.forEach(function (P) { S.panelsEl.appendChild(P.root); });
    if (next.every(function (P) { return P.key !== S.sel; })) S.sel = firstChoice();
    showSelected();
    updateSlider();
    layout();
  }
  // firstChoice: the band where somebody talks, else the band the dongle is on now, else the lowest.
  function firstChoice() {
    var talk = talking();
    for (var i = 0; i < S.panels.length; i++) if (talk[S.panels[i].key]) return S.panels[i].key;
    var live = AB.waterfall.windows().filter(function (b) { return b.live; })[0];
    return live ? live.key : (S.panels[0] ? S.panels[0].key : "");
  }
  function showSelected() {
    S.panels.forEach(function (P) {
      var on = P.key === S.sel || S.panels.length === 1;
      if (P.root.classList.contains("off") === !on) return;
      P.root.classList.toggle("off", !on);
      P.drawn = {};
    });
    renderTabs();
  }
  // select shows band key; auto = Follow chose it (a person choosing turns Follow off).
  function select(key, auto) {
    if (!auto && S.follow) setFollow(false);
    S.switchedAt = AB.waterfall.now();
    if (key === S.sel) return;
    S.sel = key;
    S.selTalkAt = -1e12;
    showSelected();
    layout();
  }
  function setFollow(on) {
    S.follow = !!on;
    AB.lsSet("ab-follow", S.follow ? "1" : "0");
    S.tsig = "";
    renderTabs();
  }
  // talking: the bands (keys) holding a channel whose squelch is open now.
  function talking() {
    var out = {}, list = AB.waterfall.windows();
    S.channels.forEach(function (c) {
      if (!S.open[c.id]) return;
      for (var i = 0; i < list.length; i++) {
        var b = list[i];
        if (Math.abs(c.freq_hz - b.centreHz) <= b.spanHz / 2) { out[b.key] = true; break; }
      }
    });
    return out;
  }
  // followStep: Follow moves to a band where somebody talks; it never leaves a band whose channel is open nor one that talked
  // within FOLLOW_MIN_MS (a reply usually follows), and never changes twice within FOLLOW_MIN_MS (automatic or chosen).
  function followStep() {
    if (!S.follow || S.panels.length < 2) return;
    var talk = talking(), now = AB.waterfall.now();
    if (talk[S.sel]) { S.selTalkAt = now; return; }
    if (now - S.switchedAt < FOLLOW_MIN_MS || now - S.selTalkAt < FOLLOW_MIN_MS) return;
    for (var i = 0; i < S.panels.length; i++) {
      if (talk[S.panels[i].key]) { select(S.panels[i].key, true); return; }
    }
  }
  // renderTabs draws the band tabs (hidden with a single band); cheap when nothing changed. The dot follows the dongle on
  // the buttons already there: rebuilding them at every window change would swallow clicks.
  function renderTabs() {
    var el = S.tabsEl;
    if (!el) return;
    var many = S.panels.length > 1, talk = many ? talking() : {};
    var sig = !many ? "" : S.panels.map(function (P) {
      return P.key + "=" + P.label + (P.key === S.sel ? "*" : "") + (talk[P.key] ? "T" : "");
    }).join("|") + (S.follow ? "|F" : "") + "|" + (AB.i18n && AB.i18n.lang ? AB.i18n.lang() : "en");
    if (sig === S.tsig) { markCurrent(); return; }
    S.tsig = sig;
    el.hidden = !many;
    el.textContent = "";
    S.tabBtns = [];
    if (!many) return;
    S.panels.forEach(function (P) {
      var b = d.createElement("button");
      b.type = "button";
      b.className = "band-tab";
      b.setAttribute("role", "tab");
      b.setAttribute("aria-selected", String(P.key === S.sel));
      b.classList.toggle("talk", !!talk[P.key]);
      var dot = d.createElement("span");
      dot.className = "bt-dot";
      dot.setAttribute("aria-hidden", "true");
      var name = d.createElement("span");
      name.className = "bt-name";
      name.textContent = P.label || "—";
      b.appendChild(dot);
      b.appendChild(name);
      if (talk[P.key]) {
        var t = d.createElement("span");
        t.className = "bt-talk";
        t.textContent = AB.t("bands.talking");
        b.appendChild(t);
      }
      b.addEventListener("click", function () { select(P.key, false); });
      el.appendChild(b);
      S.tabBtns.push({ key: P.key, el: b });
    });
    var f = d.createElement("button");
    f.type = "button";
    f.className = "band-follow";
    f.setAttribute("aria-pressed", String(S.follow));
    f.setAttribute("title", AB.t("bands.follow_hint"));
    f.textContent = AB.t("bands.follow");
    f.addEventListener("click", function () { setFollow(!S.follow); if (S.follow) { S.switchedAt = -1e12; followStep(); } });
    el.appendChild(f);
    markCurrent();
  }
  function markCurrent() {
    (S.tabBtns || []).forEach(function (t) { t.el.classList.toggle("live", AB.waterfall.current(t.key)); });
  }
  // layout sizes the panel shown: the spectrum about a third and the waterfall the rest of the screen height left by the page around
  // the plots (CHROME_PX: header, bars, tabs, controls). The same rule on a PC, a tablet and a phone (shorter minimums there).
  function layout() {
    if (!S.panelsEl || !S.panelsEl.clientWidth) return;
    var small = phone(), avail = (g.innerHeight || 1080) - (small ? CHROME_PHONE_PX : CHROME_PX);
    var specH = Math.min(340, Math.max(small ? 90 : 120, Math.round(avail * 0.35)));
    // smaller by default (the page keeps the rest for what is around it); the operator's own height wins
    var wfH = S.wfUser || Math.min(WF_DEFAULT_PX, Math.min(1400, Math.max(small ? 120 : 160, avail - specH)));
    var key = specH + "x" + wfH;
    if (key === S.layoutKey) return;
    S.layoutKey = key;
    S.panelsEl.style.setProperty("--spec-h", specH + "px");
    S.panelsEl.style.setProperty("--wf-h", wfH + "px");
    S.panels.forEach(function (P) { P.drawn = {}; });
  }

  /* ----- draw loop ----- */
  function startLoop() { if (!S.raf) { S.last = 0; S.raf = g.requestAnimationFrame(tick); } }
  function stopLoop() { if (S.raf) g.cancelAnimationFrame(S.raf); S.raf = 0; }

  // fullWindow is the span of the panel's band: from its frame, or from the status before the first frame.
  function fullWindow(P) {
    var sm = P.smoother;
    if (sm.ready) return { startHz: sm.centreHz - sm.spanHz / 2, endHz: sm.centreHz + sm.spanHz / 2 };
    var dv = S.statusDevs[S.dev];
    if (dv && dv.centre_hz && dv.sample_rate) return { startHz: dv.centre_hz - dv.sample_rate / 2, endHz: dv.centre_hz + dv.sample_rate / 2 };
    return null;
  }
  function message(P) {
    if (!S.dev) return AB.t("status.no_device");
    var age = AB.waterfall.ageMs(P.key);
    if (age < 0) return AB.t("spec.waiting");
    // a scanning dongle is on another band most of the time: the last picture stays, the indicator says how old it is
    if (!AB.waterfall.scanning() && age > 3000) return AB.t("spec.waiting");
    return "";
  }
  // paintStatus: the panel header's green "live" dot, or the steady "1.5 s ago" text (refreshed at most once per second by the waterfall).
  function paintStatus(P) {
    var wf = AB.waterfall, lang = AB.i18n && AB.i18n.lang ? AB.i18n.lang() : "en";
    var st = wf.indicator(P.ind, P.key, wf.now());
    if (!st.changed && P.lang === lang && P.statInit) return;
    P.statInit = true;
    P.lang = lang;
    P.dot.hidden = !st.live;
    P.txt.textContent = st.live ? AB.t("panel.live") : st.text;
    P.root.classList.toggle("is-live", st.live);
  }
  function fit(c) {
    var dpr = Math.min(g.devicePixelRatio || 1, 2);
    var w = Math.round(c.clientWidth * dpr), h = Math.round(c.clientHeight * dpr);
    if (c.width !== w || c.height !== h) { c.width = w; c.height = h; }
    return dpr;
  }

  function drawPanel(P, elapsed) {
    var wf = AB.waterfall, w = P.key ? wf.band(P.key) : null, dr = P.drawn;
    P.painter.show(w);
    if (w && w.last && w.last !== P.frame) { // a new real frame of this band: the smoother glides to it, never jumps
      P.frame = w.last;
      if (P.peak.on) P.peak.update(w.last);
    }
    if (P.frame) P.smoother.setFrame(P.frame);
    P.smoother.step(elapsed, S.smoothing);
    paintStatus(P);
    if (P.collapsed) return;
    var cw = P.axes.clientWidth, ch = P.axes.clientHeight;
    if (!cw) return;
    var full = fullWindow(P), win = AB.viewWindow(full, S.view);
    var dpr = Math.min(g.devicePixelRatio || 1, 2);
    var lang = AB.i18n && AB.i18n.lang ? AB.i18n.lang() : "en";
    var sc = scaleOf(P);
    var axesKey = [cw, ch, dpr, sc.referenceDb, sc.rangeDb, win ? win.startHz : "", win ? win.endHz : "", lang].join("|");
    P.painter.draw(win);
    var msg = message(P), markers = visibleMarkers(full);
    P.painter.drawBands(markers, win, S.markersVersion); // optional bands over the waterfall
    var sm = P.smoother, pool = sm.ready && win ? poolFactor(sm.levels.length * (win.endHz - win.startHz) / sm.spanHz, cw * dpr) : 1;
    var traceKey = [axesKey, sm.version, S.markersVersion, P.peak.on ? P.peak.version : -1, msg].join("|");
    if (axesKey === dr.axes && traceKey === dr.trace) return;
    if (axesKey !== dr.axes) {
      fit(P.axes);
      drawAxes(P.axes.getContext("2d"), P.axes.width, P.axes.height, dpr, sc, win, cw, ch);
      dr.axes = axesKey;
    }
    fit(P.trace);
    drawTrace(P.trace.getContext("2d"), P.trace.width, P.trace.height, dpr, {
      win: win, scale: sc, markers: markers, frame: sm.frame, levels: sm.ready ? sm.levels : null,
      peak: P.peak.on ? P.peak : null, peakFrame: P.peak.on && P.frame ? P.frame : null, message: msg, pool: pool
    });
    dr.trace = traceKey;
  }

  function tick(ts) {
    S.raf = g.requestAnimationFrame(tick);
    var elapsed = S.last ? ts - S.last : 0;
    S.last = ts;
    if (!S.panelsEl.clientWidth) return;
    AB.waterfall.advance(); // the bands the dongle has left keep scrolling
    syncPanels();
    followStep();
    renderTabs();
    for (var i = 0; i < S.panels.length; i++) if (S.panels[i].key === S.sel || S.panels.length === 1) drawPanel(S.panels[i], elapsed);
  }

  /* ----- pointer: hover tooltip, click (information only), right click (add a channel), pan, level scale ----- */
  function hzAt(P, clientX) {
    var win = AB.viewWindow(fullWindow(P), S.view);
    if (!win) return null;
    var r = P.axes.getBoundingClientRect();
    return win.startHz + (clientX - r.left) / r.width * (win.endHz - win.startHz);
  }
  function nearMarker(P, hz) {
    var best = null, ms = visibleMarkers(fullWindow(P));
    for (var i = 0; i < ms.length; i++) if (Math.abs(ms[i].hz - hz) < 5000) best = ms[i];
    return best;
  }
  function levelAt(P, hz) {
    var sm = P.smoother;
    if (!sm.ready) return null;
    var n = sm.levels.length, b = Math.round((hz - sm.centreHz) / sm.spanHz * n + n / 2);
    return b < 0 || b >= n ? null : sm.levels[b];
  }
  // tipAt fills and places the small box next to the pointer: the frequency, the level, the channel there if any; `hint` is a last line.
  function tipAt(P, e, c, pinned) {
    var hz = hzAt(P, e.clientX), tip = $("tip");
    if (hz == null) { tip.style.display = "none"; return; }
    // over the waterfall the level is the one of the row under the pointer, over the spectrum the one drawn now
    var wr = $("specWrap").getBoundingClientRect(), near = nearMarker(P, hz);
    var lv = c === P.wf ? P.painter.levelAt(hz, e.clientY) : levelAt(P, hz);
    var lvText = lv == null ? "—" : Math.round(lv) + " dBFS";
    tip.style.display = "block";
    tip.classList.toggle("pinned", !!pinned);
    tip.style.left = Math.min(wr.width - 190, Math.max(0, e.clientX - wr.left + 12)) + "px";
    tip.style.top = (e.clientY - wr.top + 12) + "px";
    tip.textContent = "";
    var b = d.createElement("b");
    if (near) {
      b.textContent = near.name;
      tip.appendChild(b);
      tip.appendChild(d.createTextNode(" · " + fmtMHz(near.hz) + " MHz"));
      tip.appendChild(d.createElement("br"));
      tip.appendChild(d.createTextNode(AB.t(near.open ? "spec.tip_talking" : "spec.tip_silent") + " · " + lvText));
    } else {
      b.textContent = fmtMHz(hz) + " MHz";
      tip.appendChild(b);
      tip.appendChild(d.createTextNode(" · " + lvText));
      // the hint only when the host has something to offer there
      var h = AB.plotHost;
      if (!pinned && !touchOnly() && (!h || !h.menu || (h.menu({ hz: hz, dev: S.dev, marker: null }) || []).length)) {
        tip.appendChild(d.createElement("br"));
        tip.appendChild(d.createTextNode(AB.t("spec.tip_click")));
      }
    }
  }
  function showTip(P, e, c) { if (!S.pinned) tipAt(P, e, c, false); }
  // A left click or a tap only shows information (the tooltip stays for a few seconds); it never opens the channel form.
  function pin(P, e, c) {
    tipAt(P, e, c, true);
    S.pinned = true;
    g.clearTimeout(S.pinTimer);
    S.pinTimer = g.setTimeout(unpin, 6000);
  }
  function unpin() {
    g.clearTimeout(S.pinTimer);
    S.pinTimer = 0;
    if (!S.pinned) return;
    S.pinned = false;
    var tip = $("tip");
    if (tip) { tip.style.display = "none"; tip.classList.toggle("pinned", false); }
  }

  // The context menu (mouse only): its entries come from the host (AB.plotHost.menu), each {text, run}.
  function closeMenu() {
    var m = $("specMenu");
    if (m && !m.hidden) m.hidden = true;
  }
  function openMenu(P, e, info) {
    var items = host() && host().menu ? host().menu(info) : [];
    if (!items || !items.length) return;
    var m = $("specMenu"), wr = $("specWrap").getBoundingClientRect();
    unpin();
    $("tip").style.display = "none";
    m.textContent = "";
    items.forEach(function (it) {
      var b = d.createElement("button");
      b.type = "button";
      b.setAttribute("role", "menuitem");
      b.textContent = it.text;
      b.addEventListener("click", function () { closeMenu(); it.run(); });
      m.appendChild(b);
    });
    m.hidden = false;
    m.style.left = Math.max(0, Math.min(wr.width - 230, e.clientX - wr.left)) + "px";
    m.style.top = Math.max(0, e.clientY - wr.top) + "px";
    var first = m.querySelector("button");
    if (first && first.focus) first.focus();
  }

  // edgeAt is the channel band whose edge lies within EDGE_PX of the pointer (Advanced mode only; the filter width
  // is an advanced setting). Returns {m, side} or null.
  function edgeAt(P, clientX) {
    if (!AB.app.advanced()) return null;
    var full = fullWindow(P), win = AB.viewWindow(full, S.view);
    if (!win) return null;
    var r = P.axes.getBoundingClientRect(), k = r.width / (win.endHz - win.startHz), ms = visibleMarkers(full), best = null, bd = EDGE_PX + 1;
    for (var i = 0; i < ms.length; i++) {
      var xl = r.left + (ms[i].hz - ms[i].half - win.startHz) * k, xr = r.left + (ms[i].hz + ms[i].half - win.startHz) * k;
      var dl = Math.abs(clientX - xl), dr = Math.abs(clientX - xr);
      if (dl < bd) { bd = dl; best = { m: ms[i] }; }
      if (dr < bd) { bd = dr; best = { m: ms[i] }; }
    }
    return best;
  }
  // saveBandwidth hands the new filter width of a channel to the host.
  function saveBandwidth(id, half) {
    var ch = null;
    for (var i = 0; i < S.channels.length; i++) if (S.channels[i].id === id) ch = S.channels[i];
    if (!ch) { S.edge = null; S.markersVersion++; return; }
    host().saveWidth(ch.raw, Math.round(2 * half / 100) * 100).then(function () {
      // the band keeps the dragged width until the new list arrives, so it never jumps back
      return loadChannels().then(function () { S.edge = null; S.markersVersion++; });
    }, function () {
      S.edge = null;
      S.markersVersion++;
    });
  }

  function levelKey(e) {
    var sc = S.scale, next = null;
    if (e.key === "ArrowUp") next = { referenceDb: sc.referenceDb + 5, rangeDb: sc.rangeDb };
    else if (e.key === "ArrowDown") next = { referenceDb: sc.referenceDb - 5, rangeDb: sc.rangeDb };
    else if (e.key === "PageUp") next = { referenceDb: sc.referenceDb, rangeDb: sc.rangeDb - 10 };
    else if (e.key === "PageDown") next = { referenceDb: sc.referenceDb, rangeDb: sc.rangeDb + 10 };
    else if (e.key === "Home") next = DEFAULT_SCALE;
    else if (e.key === "p" || e.key === "P") {
      setPeak(!S.peakOn);
      e.preventDefault();
      return;
    }
    if (!next) return;
    e.preventDefault();
    setScale(next);
  }

  function bindPointer(P) {
    var drag = null, MOVE = 4;
    // strip: the pointer is on the level scale (the labelled strip at the left of the plot)
    function strip(e, c) {
      var ax = c === P.trace ? P.axes : c;
      return ax === P.axes && e.clientX - ax.getBoundingClientRect().left < STRIP_PX;
    }
    [P.axes, P.trace, P.wf].forEach(function (c) {
      c.addEventListener("pointerdown", function (e) {
        unpin();
        closeMenu();
        if (e.button) return;
        var sc = strip(e, c);
        var eg = sc ? null : edgeAt(P, e.clientX);
        drag = { id: e.pointerId, x: e.clientX, y: e.clientY, moved: false, level: sc,
          ref: S.scale.referenceDb, pos: S.view.position, edge: eg ? eg.m : null };
        if (c.setPointerCapture) { try { c.setPointerCapture(e.pointerId); } catch (x) { /* synthetic pointer */ } }
      });
      c.addEventListener("pointermove", function (e) {
        if (drag && drag.id === e.pointerId) {
          var dx = e.clientX - drag.x, dy = e.clientY - drag.y;
          if (!drag.moved && Math.abs(dx) < MOVE && Math.abs(dy) < MOVE) return;
          drag.moved = true;
          $("tip").style.display = "none";
          if (drag.edge) {
            var hzE = hzAt(P, e.clientX);
            if (hzE != null) {
              S.edge = { id: drag.edge.id, half: Math.min(MAX_BW / 2, Math.max(MIN_BW / 2, Math.abs(hzE - drag.edge.hz))) };
              S.markersVersion++;
            }
          } else if (drag.level) {
            setScale({ referenceDb: drag.ref + dy * S.scale.rangeDb / Math.max(1, P.axes.clientHeight), rangeDb: S.scale.rangeDb });
          } else if (S.view.factor > 1) {
            var full = fullWindow(P), win = AB.viewWindow(full, S.view);
            if (win && full) {
              var free = (full.endHz - full.startHz) * (1 - 1 / S.view.factor);
              S.view.setZoom(S.view.factor, drag.pos - (dx / P.axes.clientWidth) * (win.endHz - win.startHz) / free);
            }
          }
          return;
        }
        c.style.cursor = strip(e, c) ? "ns-resize" : !edgeAt(P, e.clientX) ? "" : "ew-resize";
        P.trace.style.cursor = c.style.cursor;
        showTip(P, e, c);
      });
      var end = function (e) {
        if (!drag || drag.id !== e.pointerId) return;
        var was = drag;
        drag = null;
        if (was.edge && S.edge) {
          if (e.type === "pointercancel") { S.edge = null; S.markersVersion++; } else saveBandwidth(S.edge.id, S.edge.half);
          return;
        }
        if (was.moved || e.type === "pointercancel" || was.level) return;
        var hz = hzAt(P, e.clientX);
        if (hz == null) return;
        var info = { hz: hz, dev: S.dev, marker: nearMarker(P, hz) };
        for (var i = 0; i < S.clickHooks.length; i++) S.clickHooks[i](info);
        d.dispatchEvent(new g.CustomEvent("ab:spectrum-click", { detail: info }));
        pin(P, e, c); // information only: frequency, level, the channel there
      };
      c.addEventListener("pointerup", end);
      c.addEventListener("pointercancel", end);
      c.addEventListener("pointerleave", function () { if (!S.pinned) $("tip").style.display = "none"; });
      // right click (mouse): the menu that adds a channel at this frequency. On a touch device there is no such menu.
      c.addEventListener("contextmenu", function (e) {
        if (touchOnly()) return;
        e.preventDefault();
        if (strip(e, c)) return;
        var hz = hzAt(P, e.clientX);
        if (hz == null) return;
        openMenu(P, e, { hz: hz, dev: S.dev, marker: nearMarker(P, hz) });
      });
      c.addEventListener("dblclick", function (e) {
        if (strip(e, c)) setScale(DEFAULT_SCALE);
      });
      // the wheel over the level scale changes the range; not passive, so the page does not scroll
      c.addEventListener("wheel", function (e) {
        if (!strip(e, c)) return;
        e.preventDefault();
        setScale({ referenceDb: S.scale.referenceDb, rangeDb: S.scale.rangeDb + (e.deltaY > 0 ? 10 : -10) });
      }, { passive: false });
    });
  }

  /* ----- bar controls ----- */
  function setPeak(on) {
    on = !!on;
    S.peakOn = on;
    S.panels.forEach(function (P) { P.peak.on = on; P.peak.reset(); });
    S.view.version++;
    AB.lsSet("ab-spec-peak", on ? "1" : "0");
    // the Alpine bar component keeps the toggle's state: it listens for this
    d.dispatchEvent(new g.CustomEvent("ab:peak", { detail: on }));
  }
  function setSmoothing(name) {
    if (!PRESETS[name]) name = "medium";
    S.smoothingName = name;
    S.smoothing = PRESETS[name];
    AB.lsSet("ab-spec-smooth", name);
  }
  function setZoom(n) {
    S.view.setZoom(n, 0.5);
    negotiate();
  }
  // initBar restores what the operator chose last time; the controls themselves are Alpine (index.html, ui.js)
  function initBar() {
    var saved = AB.lsGet("ab-spec-smooth");
    if (saved && PRESETS[saved]) { S.smoothing = PRESETS[saved]; S.smoothingName = saved; }
    if (AB.lsGet("ab-spec-peak") === "1") setPeak(true);
  }

  // setWaterfallHeight sets the operator's waterfall height (null/0 = the default); fromHost marks a value read from the saved
  // configuration (nothing is written back).
  function setWaterfallHeight(px, fromHost) {
    px = typeof px === "number" && isFinite(px) && px > 0 ? Math.max(WF_MIN_PX, Math.min(WF_MAX_PX, Math.round(px))) : 0;
    if (px === (S.wfUser || 0)) return;
    S.wfUser = px;
    S.layoutKey = "";
    layout();
    if (!fromHost) S.heightHooks.forEach(function (fn) { fn(px); });
  }
  // bindGrip wires the corner grip: a drag (mouse, finger or pen) or the arrow keys; Home goes back to the default.
  function bindGrip() {
    var drag = null;
    S.panelsEl.addEventListener("pointerdown", function (e) {
      var gp = e.target && e.target.closest && e.target.closest(".wf-grip");
      if (!gp) return;
      var cv = gp.parentNode.querySelector(".bp-wf");
      drag = { y: e.clientY, h: cv ? cv.getBoundingClientRect().height : WF_DEFAULT_PX, el: gp, id: e.pointerId };
      try { gp.setPointerCapture(e.pointerId); } catch (x) { /* synthetic events */ }
      e.preventDefault();
    });
    S.panelsEl.addEventListener("pointermove", function (e) {
      if (!drag || e.pointerId !== drag.id) return;
      setWaterfallHeight(drag.h + (e.clientY - drag.y), true);
    });
    function end(e) {
      if (!drag || e.pointerId !== drag.id) return;
      drag = null;
      S.heightHooks.forEach(function (fn) { fn(S.wfUser || 0); });
    }
    S.panelsEl.addEventListener("pointerup", end);
    S.panelsEl.addEventListener("pointercancel", end);
    S.panelsEl.addEventListener("keydown", function (e) {
      if (!e.target || !e.target.classList || !e.target.classList.contains("wf-grip")) return;
      var cur = S.wfUser || (e.target.parentNode.querySelector(".bp-wf") || {}).clientHeight || WF_DEFAULT_PX;
      if (e.key === "ArrowDown") setWaterfallHeight(cur + 20);
      else if (e.key === "ArrowUp") setWaterfallHeight(cur - 20);
      else if (e.key === "Home") setWaterfallHeight(0);
      else return;
      e.preventDefault();
    });
  }

  function redrawAll() { S.panels.forEach(function (P) { P.drawn = {}; }); }
  function init() {
    var host = $("panels"), tpl = $("bandPanelTpl");
    if (!host || !tpl || !AB.app || !AB.PlotView) return;
    S.panelsEl = host;
    S.tpl = tpl;
    S.tabsEl = $("bandTabs");
    S.follow = AB.lsGet("ab-follow") !== "0";
    S.view = new AB.PlotView();
    initBar();
    bindGrip();
    if (g.ResizeObserver) new g.ResizeObserver(function () { redrawAll(); negotiate(); layout(); }).observe(host);
    g.addEventListener("resize", function () { redrawAll(); negotiate(); layout(); });
    AB.app.onTab(sync);
    AB.app.onStatus(onStatus);
    d.addEventListener("visibilitychange", sync);
    d.addEventListener("ab:session", sync);
    d.addEventListener("keydown", function (e) { if (e.key === "Escape") { unpin(); closeMenu(); } });
    d.addEventListener("pointerdown", function (e) {
      var m = $("specMenu");
      if (m && !m.hidden && !m.contains(e.target)) closeMenu();
    });
    if (AB.events) AB.events.on(onEvent);
    d.addEventListener("ab:wf-level", paintAllLevels);
    // the canvas text uses the web font: draw again once it is loaded (the first draw may have used the fallback)
    if (d.fonts && d.fonts.ready) d.fonts.ready.then(redrawAll);
  }

  AB.spectrum = {
    decodeFrame: decodeFrame, TraceSmoother: TraceSmoother, PeakHold: PeakHold, PRESETS: PRESETS,
    niceStep: niceStep, ticks: ticks, decimalsOf: decimalsOf, fmtNum: fmtNum, fmtMHz: fmtMHz, clampScale: clampScale,
    onClick: function (fn) { S.clickHooks.push(fn); },
    onFrame: function (fn) { S.frameHooks.push(fn); },
    onReset: function (fn) { S.resetHooks.push(fn); },
    poolFactor: poolFactor, feed: feed, touchOnly: touchOnly,
    syncPanels: syncPanels, panels: function () { return S.panels; }, step: tick,
    setPeak: setPeak, peak: function () { return S.peakOn; },
    setSmoothing: setSmoothing, smoothing: function () { return S.smoothingName; },
    setZoom: setZoom, zoom: function () { return S.view ? S.view.factor : 1; },
    select: function (key) { select(key, false); }, selected: function () { return S.sel; },
    setFollow: setFollow, follow: function () { return S.follow; }, FOLLOW_MIN_MS: FOLLOW_MIN_MS,
    setLevels: setLevels, setScale: function (sc) { setScale(sc); }, scale: function () { return { referenceDb: S.scale.referenceDb, rangeDb: S.scale.rangeDb }; },
    setWaterfallHeight: setWaterfallHeight, waterfallHeight: function () { return S.wfUser || 0; },
    onWaterfallHeight: function (fn) { S.heightHooks.push(fn); }, WF_DEFAULT_PX: WF_DEFAULT_PX,
    manual: function () { return S.manual; }, onLevels: function (fn) { S.levelHooks.push(fn); }, DEFAULT_SCALE: DEFAULT_SCALE,
    get view() { return S.view; }
  };

  if (d.readyState === "loading") d.addEventListener("DOMContentLoaded", init);
  else init();
})(window);
