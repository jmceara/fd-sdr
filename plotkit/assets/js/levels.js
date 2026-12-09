/* Plot kit: the levels of the spectrum and the waterfall, and the bar of controls over them.
 *
 * AB.levels: the levels, kept in the host's configuration (display) so that every browser shows the same picture. Automatic by
 * default; "Manual levels" (the host's settings) shows the sliders beside the plots (spectrum.js binds them). Read once the first
 * status arrives and whenever the host loads the document; a change made with the sliders is written one second after the last
 * move (read-modify-write of the whole document, AB.config.update).
 *   AB.levels.apply(display)   the display section of the configuration -> spectrum and waterfall (nothing is written)
 *   AB.levels.current()        the display section the page shows now
 *   AB.levels.setManual(on)    the settings switch: manual or automatic, written at once
 *
 *   abSpecBar    the Advanced bar over the spectrum (Alpine): palette, smoothing, zoom, peak hold. The state of each control
 *                lives here; the work is done by AB.waterfall / AB.spectrum, which also remember the choice per browser.
 */
(function (g) {
  "use strict";
  var AB = (g.AB = g.AB || {});

  var DISPLAY = { topDb: -15, rangeDb: 90, minDb: -95, maxDb: -45 };
  var levelTimer = 0, levelsRead = false;
  function num(v, def) { return typeof v === "number" && isFinite(v) ? v : def; }
  function applyLevels(disp) {
    disp = disp || {};
    var manual = disp.levels === "manual";
    if (AB.waterfall) {
      AB.waterfall.setRange(num(disp.waterfall_min_db, DISPLAY.minDb), num(disp.waterfall_max_db, DISPLAY.maxDb), true);
      AB.waterfall.setLevelControl(manual, true);
    }
    if (AB.spectrum && AB.spectrum.setWaterfallHeight) AB.spectrum.setWaterfallHeight(num(disp.waterfall_height_px, 0), true);
    if (AB.spectrum && AB.spectrum.setLevels) {
      AB.spectrum.setLevels(manual, { referenceDb: num(disp.spectrum_top_db, DISPLAY.topDb), rangeDb: num(disp.spectrum_range_db, DISPLAY.rangeDb) });
    }
  }
  function currentLevels() {
    var r = AB.waterfall.range(), sc = AB.spectrum.scale();
    var out = { levels: AB.waterfall.levelControl() ? "manual" : "auto", spectrum_top_db: Math.round(sc.referenceDb), spectrum_range_db: Math.round(sc.rangeDb),
      waterfall_min_db: Math.round(r.minDb), waterfall_max_db: Math.round(r.maxDb) };
    var h = AB.spectrum.waterfallHeight ? AB.spectrum.waterfallHeight() : 0;
    if (h) out.waterfall_height_px = h;
    return out;
  }
  function writeLevels() {
    g.clearTimeout(levelTimer);
    levelTimer = 0;
    var disp = currentLevels();
    return AB.config.update(function (c) {
      if (JSON.stringify(c.display || {}) === JSON.stringify(disp)) return false;
      c.display = disp;
    }).then(null, function () { /* the next move retries */ });
  }
  function saveLevels() {
    g.clearTimeout(levelTimer);
    levelTimer = g.setTimeout(writeLevels, 1000);
  }
  function setManual(on) {
    if (AB.waterfall) AB.waterfall.setLevelControl(!!on, true);
    if (AB.spectrum && AB.spectrum.setLevels) AB.spectrum.setLevels(!!on);
    return writeLevels();
  }
  function readLevels() {
    if (levelsRead || !AB.config) return;
    levelsRead = true;
    AB.config.get().then(function (c) { applyLevels(c && c.display); }, function () { levelsRead = false; });
  }
  AB.levels = { apply: applyLevels, current: currentLevels, setManual: setManual, save: saveLevels, DISPLAY: DISPLAY };
  function initLevels() {
    if (AB.waterfall && AB.waterfall.onLevels) AB.waterfall.onLevels(saveLevels);
    if (AB.spectrum && AB.spectrum.onLevels) AB.spectrum.onLevels(saveLevels);
    if (AB.spectrum && AB.spectrum.onWaterfallHeight) AB.spectrum.onWaterfallHeight(saveLevels);
    if (AB.app && AB.app.onStatus) AB.app.onStatus(readLevels);
  }
  if (g.document.readyState === "loading") g.document.addEventListener("DOMContentLoaded", initLevels);
  else initLevels();

  g.document.addEventListener("alpine:init", function () {
    g.Alpine.data("abSpecBar", function () {
      return {
        palette: "receiver", smooth: "medium", zoom: 1, peak: false,
        init: function () {
          // spectrum.js and waterfall.js have already restored the saved choices: show them
          if (AB.waterfall) this.palette = AB.waterfall.palette();
          if (AB.spectrum) { this.smooth = AB.spectrum.smoothing() || "medium"; this.peak = AB.spectrum.peak(); this.zoom = AB.spectrum.zoom(); }
        },
        setPalette: function () { AB.waterfall.setPalette(this.palette); },
        setSmooth: function () { AB.spectrum.setSmoothing(this.smooth); },
        setZoom: function (n) { this.zoom = n; AB.spectrum.setZoom(n); },
        togglePeak: function () { AB.spectrum.setPeak(!this.peak); }
      };
    });
  });
})(window);
