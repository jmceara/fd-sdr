/* Plot kit: the period filter of a page of counters (today, an exact day, month or year, a range of hours of one day,
 * or any two moments), with a heat calendar of a count per day or month. Times are the browser's local time.
 *
 *   AB.period.range(state, now)   {from, to, step, label} of a state (pure: tested without a browser)
 *   AB.period.step(state, dir)    one day, month or year back (-1) or forward (+1)
 *   AB.period.defaults(now)       the state of a first visit
 *   AB.period.mount(el, o)        draws the filter in el; o.key (where the choice is remembered, through AB.lsSet),
 *                                 o.series(from, to, step) -> Promise of [{time, n}], o.start() -> Date of the first count
 *                                 or null, o.onChange(range). Returns {range(), redraw()}.
 *
 * It reads AB.t, AB.i18n.lang, AB.lsGet and AB.lsSet (the host contract) and, when the host has it, AB.count(n) to write a
 * number.
 */
(function (g) {
  "use strict";
  var AB = (g.AB = g.AB || {});
  var MODES = ["today", "day", "month", "year", "hours", "custom"];
  // the locale keys of the modes, written whole so that a host's translation check finds them
  var MODE_KEYS = { today: "per.today", day: "per.day", month: "per.month", year: "per.year", hours: "per.hours", custom: "per.custom" };

  function esc(s) {
    return String(s).replace(/[&<>"']/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]; });
  }
  function pad(n) { return (n < 10 ? "0" : "") + n; }
  function ymd(d) { return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()); }
  function ym(d) { return d.getFullYear() + "-" + pad(d.getMonth() + 1); }
  function dayOf(s) { var a = String(s).split("-").map(Number); return new Date(a[0], (a[1] || 1) - 1, a[2] || 1); }
  function local(s) { var d = new Date(s); return isNaN(d.getTime()) ? null : d; }
  function lang() { return AB.i18n && AB.i18n.lang ? AB.i18n.lang() : "en"; }
  function fmtDay(d) { return d.toLocaleDateString(lang(), { day: "numeric", month: "short", year: "numeric" }); }
  function fmtMonth(d) { return d.toLocaleDateString(lang(), { month: "long", year: "numeric" }); }
  function t(k, p) { return AB.t ? AB.t(k, p) : k; }
  function count(n) { return AB.count ? AB.count(n) : String(n); }
  function lsGet(k) { try { return AB.lsGet ? AB.lsGet(k) : null; } catch (e) { return null; } }
  function lsSet(k, v) { try { if (AB.lsSet) AB.lsSet(k, v); } catch (e) { /* a private window: not remembered */ } }

  // defaults are the current day, month and year; a stored choice keeps its mode and values
  function defaults(now) {
    var s = ymd(now);
    return { mode: "today", day: s, month: ym(now), year: String(now.getFullYear()), hday: s, hFrom: 0, hTo: 23,
      from: ymd(new Date(now.getTime() - 7 * 864e5)) + "T00:00", to: s + "T" + pad(now.getHours()) + ":00" };
  }

  function range(p, now) {
    var from, to, label, step = "hour", d;
    switch (p.mode) {
      case "day":
      case "today":
        d = p.mode === "today" ? new Date(now.getFullYear(), now.getMonth(), now.getDate()) : dayOf(p.day);
        from = d;
        to = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1);
        label = p.mode === "today" ? t("per.today_l", { d: fmtDay(d) }) : fmtDay(d);
        break;
      case "month":
        d = dayOf(p.month + "-01");
        from = d;
        to = new Date(d.getFullYear(), d.getMonth() + 1, 1);
        label = fmtMonth(d);
        step = "day";
        break;
      case "year":
        from = new Date(+p.year, 0, 1);
        to = new Date(+p.year + 1, 0, 1);
        label = t("per.year_l", { y: p.year });
        step = "month";
        break;
      case "hours": {
        var a = Math.min(+p.hFrom, +p.hTo), b = Math.max(+p.hFrom, +p.hTo);
        d = dayOf(p.hday);
        from = new Date(d.getFullYear(), d.getMonth(), d.getDate(), a);
        to = new Date(d.getFullYear(), d.getMonth(), d.getDate(), b + 1);
        label = fmtDay(d) + ", " + pad(a) + ":00 – " + pad(b) + ":59";
        break;
      }
      default:
        from = local(p.from);
        to = local(p.to);
        if (!from || !to || to <= from) { to = now; from = new Date(now.getTime() - 7 * 864e5); }
        label = from.toLocaleString(lang(), { dateStyle: "medium", timeStyle: "short" }) + " – " + to.toLocaleString(lang(), { dateStyle: "medium", timeStyle: "short" });
        step = to - from <= 2 * 864e5 ? "hour" : "day";
    }
    return { from: from, to: to, step: step, label: label };
  }

  // step moves a day, month or year back (-1) or forward (+1).
  function step(p, dir) {
    var d;
    if (p.mode === "day") { d = dayOf(p.day); p.day = ymd(new Date(d.getFullYear(), d.getMonth(), d.getDate() + dir)); }
    if (p.mode === "month") { d = dayOf(p.month + "-01"); p.month = ym(new Date(d.getFullYear(), d.getMonth() + dir, 1)); }
    if (p.mode === "year") p.year = String(+p.year + dir);
  }

  function heatCol(v) { return "color-mix(in srgb,var(--accent) " + Math.round(8 + v * 80) + "%,var(--surface2))"; }

  function mount(el, o) {
    var now = new Date(), p = defaults(now), pick = 0, heat = {}, asked = {};
    try { var saved = JSON.parse(lsGet(o.key) || "null"); if (saved && MODES.indexOf(saved.mode) >= 0) Object.keys(p).forEach(function (k) { if (saved[k] != null) p[k] = saved[k]; }); } catch (e) { /* a damaged choice: the defaults */ }

    function save() { lsSet(o.key, JSON.stringify(p)); }

    // series of the calendar (one month by day) or of the strip (one year by month), fetched once per view
    function counts(from, to, stp) {
      var k = from.getTime() + "|" + stp;
      if (heat[k]) return heat[k];
      if (!asked[k] && o.series) {
        asked[k] = true;
        o.series(from, to, stp).then(function (list) {
          var m = {};
          (list || []).forEach(function (x) { var d = new Date(x.time); m[stp === "day" ? ymd(d) : ym(d)] = x.n; });
          heat[k] = m;
          draw();
        }, function () { /* no colours */ });
      }
      return {};
    }

    function seg() {
      return '<div class="seg2" role="group">' + MODES.map(function (m) {
        return '<button type="button" data-pmode="' + m + '" aria-pressed="' + (p.mode === m) + '">' + esc(t(MODE_KEYS[m])) + "</button>";
      }).join("") + "</div>";
    }

    function calendar() {
      var d = dayOf(p.day), y = d.getFullYear(), m = d.getMonth(), first = new Date(y, m, 1), days = new Date(y, m + 1, 0).getDate();
      var off = (first.getDay() + 6) % 7, c = counts(first, new Date(y, m + 1, 1), "day"), top = 1, i, h = "";
      Object.keys(c).forEach(function (k) { top = Math.max(top, c[k]); });
      for (i = 0; i < 7; i++) h += '<span class="h">' + esc(new Date(2024, 0, 1 + i).toLocaleDateString(lang(), { weekday: "narrow" })) + "</span>";
      for (i = 0; i < off; i++) h += "<span></span>";
      for (i = 1; i <= days; i++) {
        var dt = new Date(y, m, i), iso = ymd(dt), fut = dt > now, n = c[iso] || 0;
        h += '<button type="button" title="' + esc(iso + (n ? " · " + count(n) : "")) + '" class="' + (iso === p.day ? "sel" : "") + (fut ? " fut" : "") +
          '" style="background:' + (fut || !n ? "var(--surface2)" : heatCol(n / top)) + '"' + (fut ? " disabled" : ' data-pday="' + iso + '"') + ">" + i + "</button>";
      }
      return '<div class="field"><label>' + esc(t("per.cal", { m: fmtMonth(first) })) + '</label><div class="cal">' + h + "</div></div>";
    }

    function monthStrip() {
      var y = +p.month.slice(0, 4), c = counts(new Date(y, 0, 1), new Date(y + 1, 0, 1), "month"), top = 1, h = "", m;
      Object.keys(c).forEach(function (k) { top = Math.max(top, c[k]); });
      for (m = 0; m < 12; m++) {
        var d = new Date(y, m, 1), iso = ym(d), dis = d > now, n = c[iso] || 0;
        h += '<button type="button" class="' + (iso === p.month ? "sel" : "") + '" style="background:' + (dis || !n ? "var(--surface2)" : heatCol(n / top)) + (dis ? ";opacity:.35" : "") + '"' +
          (dis ? " disabled" : ' data-pmonth="' + iso + '"') + ">" + esc(d.toLocaleDateString(lang(), { month: "short" })) + "<small>" + (n ? esc(count(n)) : "–") + "</small></button>";
      }
      return '<div class="field"><label>' + esc(t("per.months", { y: y })) + '</label><div class="strip">' + h + "</div></div>";
    }

    function yearStrip() {
      var s = o.start && o.start(), y0 = s ? s.getFullYear() : now.getFullYear(), h = "", y;
      for (y = y0; y <= now.getFullYear(); y++) h += '<button type="button" style="min-width:72px" class="' + (String(y) === p.year ? "sel" : "") + '" data-pyear="' + y + '">' + y + "</button>";
      return '<div class="field"><label>' + esc(t("per.years")) + '</label><div class="strip">' + h + "</div></div>";
    }

    function hourOpts(v) {
      var h = "", i;
      for (i = 0; i < 24; i++) h += '<option value="' + i + '"' + (+v === i ? " selected" : "") + ">" + pad(i) + ":00</option>";
      return h;
    }

    function pickers() {
      var a = Math.min(+p.hFrom, +p.hTo), b = Math.max(+p.hFrom, +p.hTo), h = "", i;
      switch (p.mode) {
        case "day":
          return '<div class="pickers"><div class="field"><label>' + esc(t("per.exact_day")) + '</label><input type="date" data-pin="day" value="' + esc(p.day) + '" max="' + ymd(now) + '"></div>' + calendar() + "</div>";
        case "month":
          return '<div class="pickers"><div class="field"><label>' + esc(t("per.exact_month")) + '</label><input type="month" data-pin="month" value="' + esc(p.month) + '" max="' + ym(now) + '"></div>' + monthStrip() + "</div>";
        case "year":
          return '<div class="pickers">' + yearStrip() + "</div>";
        case "hours":
          for (i = 0; i < 24; i++) h += '<button type="button" class="' + (i >= a && i <= b ? "in" : "") + '" data-phour="' + i + '">' + pad(i) + "</button>";
          return '<div class="pickers"><div class="field"><label>' + esc(t("per.hday")) + '</label><input type="date" data-pin="hday" value="' + esc(p.hday) + '" max="' + ymd(now) + '"></div>' +
            '<div class="field"><label>' + esc(t("per.from")) + '</label><select data-pin="hFrom">' + hourOpts(p.hFrom) + "</select></div>" +
            '<div class="field"><label>' + esc(t("per.to_incl")) + '</label><select data-pin="hTo">' + hourOpts(p.hTo) + "</select></div></div>" +
            '<div class="field"><label>' + esc(t("per.hours_hint")) + '</label><div class="strip hours">' + h + "</div></div>";
        case "custom":
          return '<div class="pickers"><div class="field"><label>' + esc(t("per.from")) + '</label><input type="datetime-local" data-pin="from" value="' + esc(p.from) + '"></div>' +
            '<div class="field"><label>' + esc(t("per.to")) + '</label><input type="datetime-local" data-pin="to" value="' + esc(p.to) + '"></div>' +
            '<div class="chips"><button type="button" class="btn sm" data-pquick="7">' + esc(t("per.last7")) + '</button><button type="button" class="btn sm" data-pquick="30">' + esc(t("per.last30")) +
            '</button><button type="button" class="btn sm" data-pquick="all">' + esc(t("per.all")) + "</button></div></div>";
      }
      return "";
    }

    function draw() {
      var nav = ["day", "month", "year"].indexOf(p.mode) >= 0 ?
        '<span class="nav"><button type="button" class="btn sm" data-pstep="-1" aria-label="' + esc(t("per.prev")) + '">&lsaquo;</button><button type="button" class="btn sm" data-pstep="1" aria-label="' + esc(t("per.next")) + '">&rsaquo;</button></span>' : "";
      el.innerHTML = '<div class="period"><div class="row">' + seg() + nav + "</div>" + pickers() + "</div>";
    }

    function changed() { save(); draw(); if (o.onChange) o.onChange(range(p, new Date())); }

    el.addEventListener("click", function (ev) {
      var b = ev.target.closest("button");
      if (!b || !el.contains(b)) return;
      var ds = b.dataset;
      if (ds.pmode) p.mode = ds.pmode;
      else if (ds.pstep) step(p, +ds.pstep);
      else if (ds.pday) p.day = ds.pday;
      else if (ds.pmonth) p.month = ds.pmonth;
      else if (ds.pyear) p.year = ds.pyear;
      else if (ds.phour) {
        if (pick === 0) { p.hFrom = p.hTo = +ds.phour; pick = 1; } else { p.hTo = +ds.phour; pick = 0; }
      } else if (ds.pquick) {
        var n = new Date(), s = ds.pquick === "all" ? (o.start && o.start()) || new Date(n.getTime() - 365 * 864e5) : new Date(n.getTime() - (+ds.pquick) * 864e5);
        p.from = ymd(s) + "T" + pad(s.getHours()) + ":00";
        p.to = ymd(n) + "T" + pad(n.getHours()) + ":" + pad(n.getMinutes());
      } else return;
      changed();
    });
    el.addEventListener("change", function (ev) {
      var k = ev.target.getAttribute("data-pin");
      if (!k || !ev.target.value) return;
      p[k] = k === "hFrom" || k === "hTo" ? +ev.target.value : ev.target.value;
      changed();
    });
    draw();
    return {
      range: function () { return range(p, new Date()); },
      redraw: function () { heat = {}; asked = {}; now = new Date(); draw(); }
    };
  }

  AB.period = { range: range, step: step, defaults: defaults, mount: mount };
})(window);
