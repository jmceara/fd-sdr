/* Plot kit: the look of a page (colour theme, layout, density), the same choices in every application built on this
 * library. Inside a host application (the page in a same-origin frame, its address with embed=1) the page wears the
 * host's look: the host's colour tokens are copied as they are, whatever theme it uses, and its data-layout and
 * data-density attributes are followed, live. Alone, the choices belong to the user and are remembered in the browser.
 *
 * The look is written on the root element: data-theme ("light" or "dark", the family the page's own style sheet
 * knows), data-palette (the theme itself; the kit's style sheet holds the palettes beyond light and dark), data-layout
 * and data-density. A hosted page gets the host's tokens as inline custom properties instead of a palette.
 *
 *   AB.appstyle.THEMES, LAYOUTS, DENSITIES  the values; their texts are look.theme_<id>, look.layout_<id>, look.density_<id>
 *   AB.appstyle.TOKENS             the colour and shape tokens copied from a host
 *   AB.appstyle.start(prefix)      applies the look: the host's when embedded, else the one remembered under
 *                                  <prefix>-theme, <prefix>-layout and <prefix>-density (through AB.lsGet)
 *   AB.appstyle.embedded()         true when the address asks for embed mode
 *   AB.appstyle.hosted()           true while the look comes from a host page
 *   AB.appstyle.get(kind)          the value in force: kind is "theme", "layout" or "density"
 *   AB.appstyle.set(kind, value)   changes and remembers one (nothing while hosted: the host decides)
 *   AB.appstyle.bind(root)         fills and wires the selects of root marked data-style="theme|layout|density"
 *   AB.appstyle.onChange(fn)       fn(kind, value) after every change, also one that comes from the host
 *   AB.appstyle.family(theme)      "light" or "dark" (pure); clean(kind, value) a known value or the default (pure)
 *   AB.appstyle.luminance(css)     0..1 for a colour written #rgb, #rrggbb, rgb() or rgba(); null otherwise (pure)
 */
(function (g) {
  "use strict";
  var AB = (g.AB = g.AB || {});

  var THEMES = ["auto", "dark", "light", "radar", "ocean", "terminal", "cyberpunk", "nord", "forest", "modern"];
  var LAYOUTS = ["standard", "sidebar", "accordion", "wizard", "hub"];
  var DENSITIES = ["comfortable", "compact"];
  var LISTS = { theme: THEMES, layout: LAYOUTS, density: DENSITIES };
  // the text of each value (written out, so a check of the translations finds every key)
  var KEYS = {
    auto: "look.theme_auto", dark: "look.theme_dark", light: "look.theme_light", radar: "look.theme_radar", ocean: "look.theme_ocean",
    terminal: "look.theme_terminal", cyberpunk: "look.theme_cyberpunk", nord: "look.theme_nord", forest: "look.theme_forest",
    modern: "look.theme_modern", standard: "look.layout_standard", sidebar: "look.layout_sidebar", accordion: "look.layout_accordion",
    wizard: "look.layout_wizard", hub: "look.layout_hub", comfortable: "look.density_comfortable", compact: "look.density_compact"
  };
  var DEFAULTS = { theme: "auto", layout: "standard", density: "comfortable" };
  var TOKENS = ["--bg", "--surface", "--surface2", "--border", "--accent", "--accent2", "--danger", "--warn", "--success",
    "--text", "--text2", "--text3", "--shadow", "--radius", "--radius-lg"];

  var prefix = "", hostWin = null, hooks = [];
  var cur = { theme: DEFAULTS.theme, layout: DEFAULTS.layout, density: DEFAULTS.density };

  function lsGet(k) { try { return AB.lsGet ? AB.lsGet(k) : null; } catch (e) { return null; } }
  function lsSet(k, v) { try { if (AB.lsSet) AB.lsSet(k, v); } catch (e) { /* a private window: not remembered */ } }
  function root() { return g.document && g.document.documentElement; }

  function clean(kind, v) {
    var list = LISTS[kind];
    return list && list.indexOf(v) >= 0 ? v : DEFAULTS[kind];
  }
  function family(theme) {
    if (theme === "light") return "light";
    if (theme === "auto") return g.matchMedia && g.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    return "dark";
  }
  function luminance(css) {
    css = String(css || "").trim();
    var r, gr, b, m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(css);
    if (m) {
      var h = m[1].length === 3 ? m[1].replace(/./g, "$&$&") : m[1];
      r = parseInt(h.slice(0, 2), 16); gr = parseInt(h.slice(2, 4), 16); b = parseInt(h.slice(4, 6), 16);
    } else {
      m = /^rgba?\(\s*(\d+)[ ,]+(\d+)[ ,]+(\d+)(?:[ ,/]+([\d.]+))?/.exec(css);
      if (!m || (m[4] !== undefined && +m[4] === 0)) return null;
      r = +m[1]; gr = +m[2]; b = +m[3];
    }
    return (0.2126 * r + 0.7152 * gr + 0.0722 * b) / 255;
  }
  function embedded() {
    try { return /(^|[?&])embed=1(&|$)/.test(g.location.search); } catch (e) { return false; }
  }

  function changed(kind) {
    hooks.forEach(function (fn) { try { fn(kind, cur[kind]); } catch (e) { /* one listener must not stop the others */ } });
  }
  function attr(name, v) {
    var r = root();
    if (!r) return;
    if (v) r.setAttribute(name, v); else r.removeAttribute(name);
  }

  // paint writes the user's own look (alone, or embedded without a reachable host).
  function paint() {
    var t = cur.theme;
    attr("data-theme", t === "auto" ? "" : family(t));
    attr("data-palette", t === "auto" || t === "light" || t === "dark" ? "" : t);
    attr("data-layout", cur.layout);
    attr("data-density", cur.density);
  }

  // followHost copies the host's look now and whenever the host changes it. False when there is no host to read.
  function followHost() {
    var p;
    try { p = g.parent; if (!p || p === g) return false; void p.document.body; } catch (e) { return false; }
    hostWin = p;
    function sync() {
      try {
        var pd = p.document, cs = p.getComputedStyle(pd.body), r = root(), was = { layout: cur.layout, density: cur.density };
        TOKENS.forEach(function (k) {
          var v = String(cs.getPropertyValue(k) || "").trim();
          if (v) r.style.setProperty(k, v); else r.style.removeProperty(k);
        });
        // the --bg token is already the new colour when the attribute changes (the painted background may still be fading)
        var l = luminance(cs.getPropertyValue("--bg"));
        if (l === null) l = luminance(cs.backgroundColor);
        if (l !== null) attr("data-theme", l < 0.5 ? "dark" : "light");
        attr("data-palette", "");
        var hostTheme = pd.documentElement.getAttribute("data-theme") || "";
        if (hostTheme !== cur.theme) { cur.theme = hostTheme; changed("theme"); }
        cur.layout = clean("layout", pd.documentElement.getAttribute("data-layout") || "");
        cur.density = clean("density", pd.documentElement.getAttribute("data-density") || "");
        attr("data-layout", cur.layout);
        attr("data-density", cur.density);
        if (was.layout !== cur.layout) changed("layout");
        if (was.density !== cur.density) changed("density");
      } catch (e) { /* the host went away: the last look stays */ }
    }
    sync();
    try {
      var mo = new g.MutationObserver(sync), o = { attributes: true, attributeFilter: ["data-theme", "data-layout", "data-density", "class", "style"] };
      mo.observe(p.document.documentElement, o);
      mo.observe(p.document.body, o);
    } catch (e) { /* no observer: the look is read once */ }
    return true;
  }

  function start(pfx) {
    prefix = String(pfx || "");
    if (embedded()) {
      var q = "";
      try { q = (/[?&]theme=(light|dark)(&|$)/.exec(g.location.search) || [])[1] || ""; } catch (e) { /* no address */ }
      cur = { theme: q || "auto", layout: DEFAULTS.layout, density: DEFAULTS.density };
      paint();
      followHost();
      return;
    }
    cur = { theme: clean("theme", lsGet(prefix + "-theme")), layout: clean("layout", lsGet(prefix + "-layout")), density: clean("density", lsGet(prefix + "-density")) };
    paint();
  }

  function set(kind, v) {
    if (!LISTS[kind] || hostWin) return;
    cur[kind] = clean(kind, v);
    lsSet(prefix + "-" + kind, cur[kind] === DEFAULTS[kind] ? "" : cur[kind]);
    paint();
    changed(kind);
  }

  function bind(el) {
    if (!el || !el.querySelectorAll) return;
    var sels = Array.prototype.slice.call(el.querySelectorAll("select[data-style]"));
    function fill() {
      sels.forEach(function (s) {
        var kind = s.getAttribute("data-style"), list = LISTS[kind];
        if (!list) return;
        s.innerHTML = list.map(function (id) {
          var label = AB.t ? AB.t(KEYS[id]) : id;
          return '<option value="' + id + '">' + String(label).replace(/[&<>"]/g, function (c) { return "&#" + c.charCodeAt(0) + ";"; }) + "</option>";
        }).join("");
        s.value = clean(kind, cur[kind]);
        s.disabled = !!hostWin;
      });
    }
    sels.forEach(function (s) {
      s.addEventListener("change", function () { set(s.getAttribute("data-style"), s.value); });
    });
    hooks.push(function (kind, v) {
      sels.forEach(function (s) { if (s.getAttribute("data-style") === kind) s.value = clean(kind, v); });
    });
    fill();
    return { refresh: fill };
  }

  AB.appstyle = {
    THEMES: THEMES, LAYOUTS: LAYOUTS, DENSITIES: DENSITIES, TOKENS: TOKENS,
    start: start,
    embedded: embedded,
    hosted: function () { return !!hostWin; },
    get: function (kind) { return cur[kind]; },
    set: set,
    bind: bind,
    onChange: function (fn) { hooks.push(fn); },
    family: family,
    clean: clean,
    luminance: luminance
  };
})(window);
