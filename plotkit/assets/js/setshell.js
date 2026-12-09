/* Plot kit: the shell of a settings page. One panel per area with a navigation beside it (a row of tabs on a narrow
 * screen), a search over every setting, and a sticky bar with Cancel / Apply / Save that says where the changes stand:
 *
 *   no pending changes        nothing to do
 *   changed, not applied yet  the form differs from what the receiver uses
 *   applied, not saved        the receiver uses the changes, a restart goes back to the saved settings
 *
 * Apply uses the changes now without keeping them; Save applies them and keeps them; Cancel undoes every change since the
 * last Save (also one that was applied). The page decides what each button does and when the form is "changed": the
 * shell only draws and calls.
 *
 *   AB.setshell.state(dirty, applied)  {key, cancel, apply, save}: the line of the bar and which buttons work (pure)
 *   AB.setshell.matches(text, q)       true when a setting's text holds the search (any case, accents ignored) (pure)
 *   AB.setshell.layoutOf(v)            the navigation style of a page layout; "sidebar" when it names none (pure)
 *   AB.setshell.ICONS                  the icon names a section may ask for (data-ic)
 *   AB.setshell.mount(root, o)         turns the sections of root into the shell. A section is an element with class
 *                                      "set-sec", data-sec="id" and optionally data-ic="icon"; its first h3 is the title
 *                                      and its ".desc" the line under it. Its settings are the ".field", ".opt" and
 *                                      "[data-set-item]" elements inside it. The page may write the frame
 *                                      itself (.set-content with the sections, optional .set-head, .set-nav
 *                                      and .unsaved): then nothing is moved. o.key (where the section shown is
 *                                      remembered, through AB.lsSet), o.apply(), o.save(), o.cancel() (each may return a
 *                                      promise; the bar is busy until it settles). Returns {set(dirty, applied),
 *                                      refresh(), go(id), current()}.
 *
 * It reads AB.t, AB.lsGet and AB.lsSet (the host contract). A section the page hides itself (the hidden attribute or a
 * rule of its own style sheet) is left out of the navigation and of the search.
 *
 * The navigation follows the layout of the page (data-layout of the root element, see appstyle.js), and changes with
 * it: "sidebar" a column beside the panel, "standard" a row of tabs above it, "accordion" every area as a header that
 * opens in place, "hub" a grid of cards above the panel, "wizard" numbered steps with Previous / Next. A search shows
 * every matching area in all of them.
 */
(function (g) {
  "use strict";
  var AB = (g.AB = g.AB || {});

  function t(k, p) { return AB.t ? AB.t(k, p) : k; }
  function lsGet(k) { try { return AB.lsGet ? AB.lsGet(k) : null; } catch (e) { return null; } }
  function lsSet(k, v) { try { if (AB.lsSet) AB.lsSet(k, v); } catch (e) { /* a private window: not remembered */ } }
  function esc(s) {
    return String(s).replace(/[&<>"']/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]; });
  }
  function fold(s) { return String(s || "").toLowerCase().normalize("NFD").replace(/[̀-ͯ]/g, "").replace(/\s+/g, " "); }

  // state: the bar of a form. dirty = the form has changes not applied; applied = the receiver uses changes not saved.
  function state(dirty, applied) {
    if (dirty) return { key: "sb.dirty", cancel: true, apply: true, save: true };
    if (applied) return { key: "sb.applied", cancel: true, apply: false, save: true };
    return { key: "sb.idle", cancel: false, apply: false, save: false };
  }
  function matches(text, q) {
    q = fold(q).trim();
    return !q || fold(text).indexOf(q) >= 0;
  }

  // simple line icons (24 x 24, stroke = currentColor)
  var ICONS = {
    station: '<circle cx="12" cy="12" r="2"/><path d="M8.5 8.5a5 5 0 0 0 0 7M15.5 8.5a5 5 0 0 1 0 7M5.6 5.6a9 9 0 0 0 0 12.8M18.4 5.6a9 9 0 0 1 0 12.8"/>',
    radio: '<rect x="3" y="8" width="18" height="12" rx="2"/><path d="M7 8l10-5"/><circle cx="8" cy="14" r="2"/><path d="M14 13h4M14 16h4"/>',
    clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
    map: '<path d="M9 4L3 6v14l6-2 6 2 6-2V4l-6 2z"/><path d="M9 4v14M15 6v14"/>',
    bell: '<path d="M6 16V11a6 6 0 0 1 12 0v5l2 2H4z"/><path d="M10 20a2 2 0 0 0 4 0"/>',
    cpu: '<rect x="6" y="6" width="12" height="12" rx="1"/><path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4"/>',
    wave: '<path d="M2 12c2-6 4-6 6 0s4 6 6 0 4-6 6 0"/>',
    palette: '<path d="M12 3a9 9 0 1 0 0 18c1 0 1.5-.8 1.5-1.6 0-1.3-1-1.4-1-2.4 0-.8.7-1.5 1.5-1.5H16a5 5 0 0 0 5-5c0-4.1-4-7.5-9-7.5z"/><circle cx="7.5" cy="11" r="1"/><circle cx="10" cy="7" r="1"/><circle cx="15" cy="7.5" r="1"/>',
    db: '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/>',
    key: '<circle cx="8" cy="15" r="4"/><path d="M11 12l9-9M17 6l3 3M14 9l2 2"/>',
    warn: '<path d="M12 3l10 18H2z"/><path d="M12 10v5M12 18v.5"/>',
    flag: '<path d="M5 21V4M5 4h11l-2 4 2 4H5"/>',
    head: '<path d="M4 15v-3a8 8 0 0 1 16 0v3"/><rect x="3" y="15" width="4" height="6" rx="1"/><rect x="17" y="15" width="4" height="6" rx="1"/>',
    rec: '<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="4"/>',
    vol: '<path d="M4 9v6h4l5 4V5L8 9z"/><path d="M16 9a4 4 0 0 1 0 6M19 6a8 8 0 0 1 0 12"/>',
    noise: '<path d="M2 12h3l2-6 3 12 3-9 2 5 2-2h5"/>',
    mic: '<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v3"/>',
    mix: '<path d="M6 4v16M12 4v16M18 4v16"/><rect x="4" y="13" width="4" height="3" rx="1"/><rect x="10" y="7" width="4" height="3" rx="1"/><rect x="16" y="11" width="4" height="3" rx="1"/>',
    copy: '<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M4 16V6a2 2 0 0 1 2-2h10"/>',
    sd: '<path d="M7 3h8l4 4v14H7z"/><path d="M10 7v3M13 7v3M16 9v1"/>',
    plane: '<path d="M10.5 3.5a1.5 1.5 0 0 1 3 0V9l7 4v2l-7-2v4l2 1.5V20l-3.5-1L8.5 20v-1.5l2-1.5v-4l-7 2v-2l7-4z"/>',
    gear: '<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M4.9 19.1L7 17M17 7l2.1-2.1"/>'
  };
  function icon(name) {
    return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
      (ICONS[name] || ICONS.gear) + "</svg>";
  }
  var SEARCH = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="M20 20l-4-4"/></svg>';
  var LAYOUTS = ["standard", "sidebar", "accordion", "wizard", "hub"];

  // layoutOf: the navigation style for a page layout (the sidebar one when the page names none).
  function layoutOf(v) { return LAYOUTS.indexOf(v) >= 0 ? v : "sidebar"; }

  function mount(root, o) {
    o = o || {};
    var d = root.ownerDocument, secs = [], cur = lsGet(o.key || "") || "", dirty = false, applied = false, busy = false;
    // the page may write the frame itself (a .set-content holding the sections, and optionally .set-head, .set-nav and
    // .unsaved): nothing is moved then, which keeps a framework's bindings in place. Otherwise it is built around them.
    function piece(sel, tag, cls) { var el = root.querySelector(sel); if (!el) { el = d.createElement(tag); el.className = cls; } return el; }
    var content = root.querySelector(".set-content"), built = !content;
    var head = piece(".set-head", "div", "set-head"), row = piece(".set-row", "div", "set-row"), nav = piece(".set-nav", "nav", "set-nav"),
      bar = piece(".unsaved", "div", "unsaved idle"), none = d.createElement("div");
    if (built) { content = d.createElement("div"); content.className = "set-content"; }
    root.classList.add("set-shell");
    Array.prototype.forEach.call((built ? root : content).children, function (el) { if (el.classList.contains("set-sec")) secs.push(el); });
    if (!head.querySelector("input")) head.innerHTML = '<div class="set-search">' + SEARCH + '<input type="search" autocomplete="off" spellcheck="false"></div><span class="small set-count" role="status"></span>';
    none.className = "card set-none";
    none.hidden = true;
    bar.setAttribute("role", "region");
    if (built) {
      var first = secs[0] || null;
      root.insertBefore(head, first);
      root.insertBefore(row, first);
      row.appendChild(nav);
      row.appendChild(content);
      secs.forEach(function (s) { content.appendChild(s); });
      root.appendChild(bar);
    } else {
      if (!head.parentNode) root.insertBefore(head, root.firstChild);
      if (!nav.parentNode) content.parentNode.insertBefore(nav, content);
      if (!bar.parentNode) root.appendChild(bar);
    }
    secs.forEach(function (s) {
      var h = s.querySelector(".card-h");
      if (h && !h.querySelector(".ico")) {
        var ic = d.createElement("span");
        ic.className = "ico";
        ic.innerHTML = icon(s.getAttribute("data-ic"));
        h.insertBefore(ic, h.firstChild);
      }
    });
    content.appendChild(none);
    // Previous / Next of the wizard layout
    var foot = d.createElement("div");
    foot.className = "set-foot";
    foot.hidden = true;
    content.appendChild(foot);
    var input = head.querySelector("input"), count = head.querySelector(".set-count");
    function layout() { return layoutOf(d.documentElement && d.documentElement.getAttribute("data-layout")); }

    function title(s) { var h = s.querySelector("h3"); return h ? h.textContent.trim() : s.getAttribute("data-sec"); }
    // shown: the sections the page itself does not hide (its own hidden attribute or style rules)
    function shown() {
      return secs.filter(function (s) {
        var had = s.classList.contains("set-off");
        s.classList.remove("set-off");
        var on = !s.hidden && (!g.getComputedStyle || g.getComputedStyle(s).display !== "none");
        if (had) s.classList.add("set-off");
        return on;
      });
    }
    // items: the settings of a section, without the ones nested in another setting
    function items(s) {
      var all = Array.prototype.slice.call(s.querySelectorAll(".field, .opt, [data-set-item]"));
      return all.filter(function (el) {
        for (var p = el.parentElement; p && p !== s; p = p.parentElement) if (all.indexOf(p) >= 0) return false;
        return true;
      });
    }

    function draw() {
      var vis = shown(), q = input.value.trim(), list = [], total = 0, lay = layout();
      root.setAttribute("data-set-layout", lay);
      if (!vis.some(function (s) { return s.getAttribute("data-sec") === cur; })) cur = vis.length ? vis[0].getAttribute("data-sec") : "";
      secs.forEach(function (s) {
        var on = vis.indexOf(s) >= 0, n = 0, all = !q || matches(title(s) + " " + ((s.querySelector(".desc") || {}).textContent || ""), q);
        var mine = s.getAttribute("data-sec") === cur;
        items(s).forEach(function (el) {
          var hit = !!q && matches(el.textContent, q);
          el.classList.toggle("set-miss", !!q && !all && !hit);
          el.classList.toggle("set-hit", hit);
          if (hit) n++;
        });
        // the accordion keeps every area on the page, the others closed down to their header
        var show = on && (q ? all || n > 0 : lay === "accordion" || mine);
        s.classList.toggle("set-off", !show);
        s.classList.toggle("set-shut", !q && lay === "accordion" && !mine);
        var h = s.querySelector(".card-h");
        if (h) {
          if (!q && lay === "accordion") { h.setAttribute("role", "button"); h.setAttribute("tabindex", "0"); h.setAttribute("aria-expanded", String(mine)); }
          else { h.removeAttribute("role"); h.removeAttribute("tabindex"); h.removeAttribute("aria-expanded"); }
        }
        if (on && (!q || all || n > 0)) list.push({ id: s.getAttribute("data-sec"), ic: s.getAttribute("data-ic"), title: title(s), desc: ((s.querySelector(".desc") || {}).textContent || "").trim(), n: n });
        if (show) total += n;
      });
      var at = -1;
      list.forEach(function (x, i) { if (x.id === cur) at = i; });
      nav.innerHTML = '<span class="lbl">' + esc(t("sb.nav")) + "</span>" + list.map(function (x, i) {
        var mark = lay === "wizard" && !q ? '<span class="set-step">' + (i < at ? "&#10003;" : String(i + 1)) + "</span>" : icon(x.ic);
        var cls = (!q && x.id === cur ? "active" : "") + (lay === "wizard" && !q && i < at ? " done" : "");
        return '<button type="button" data-set-go="' + esc(x.id) + '"' + (cls.trim() ? ' class="' + cls.trim() + '"' : "") + (!q && x.id === cur ? ' aria-current="true"' : "") + ">" + mark +
          "<span>" + esc(x.title) + (lay === "hub" && x.desc ? '<small class="set-desc">' + esc(x.desc) + "</small>" : "") + "</span>" + (q ? '<span class="n">' + x.n + "</span>" : "") + "</button>";
      }).join("");
      // a narrow page lays the navigation out as one scrolling row: keep the current area in sight
      var on = nav.querySelector(".active");
      if (on && nav.scrollWidth > nav.clientWidth) nav.scrollLeft = Math.max(0, on.offsetLeft - nav.offsetLeft - 8);
      foot.hidden = !(lay === "wizard" && !q && list.length > 1);
      foot.innerHTML = foot.hidden ? "" :
        '<button type="button" class="btn sm" data-set-go="' + esc((list[at - 1] || list[0]).id) + '"' + (at <= 0 ? " disabled" : "") + ">" + esc(t("sb.prev")) + "</button>" +
        '<span class="sp" style="flex:1"></span>' +
        '<button type="button" class="btn sm primary" data-set-go="' + esc((list[at + 1] || list[list.length - 1]).id) + '"' + (at >= list.length - 1 ? " disabled" : "") + ">" + esc(t("sb.next")) + "</button>";
      none.hidden = !(q && !list.length);
      none.innerHTML = '<div class="card-b muted">' + esc(t("sb.none", { q: q })) + "</div>";
      count.textContent = q ? t("sb.count", { n: total }) : "";
      drawBar();
    }

    function drawBar() {
      var s = state(dirty, applied);
      bar.classList.toggle("idle", !dirty && !applied);
      bar.innerHTML = '<span class="small' + (s.key === "sb.idle" ? " muted" : "") + '"><b>' + esc(t(s.key)) + "</b>" +
        (s.key === "sb.applied" ? ' <span class="muted">' + esc(t("sb.applied_note")) + "</span>" : "") + "</span>" +
        '<span class="sp" style="flex:1"></span>' +
        '<button type="button" class="btn sm" data-set-act="cancel" title="' + esc(t("sb.cancel_title")) + '"' + (s.cancel && !busy ? "" : " disabled") + ">" + esc(t("sb.cancel")) + "</button>" +
        '<button type="button" class="btn sm" data-set-act="apply" title="' + esc(t("sb.apply_title")) + '"' + (s.apply && !busy ? "" : " disabled") + ">" + esc(t("sb.apply")) + "</button>" +
        '<button type="button" class="btn sm primary" data-set-act="save" title="' + esc(t("sb.save_title")) + '"' + (s.save && !busy ? "" : " disabled") + ">" + esc(t("sb.save")) + "</button>" +
        '<span class="small muted set-legend">' + esc(t("sb.legend")) + "</span>";
    }

    function go(id) {
      cur = id;
      lsSet(o.key || "", id);
      if (input.value.trim()) {
        var s = secs.filter(function (x) { return x.getAttribute("data-sec") === id; })[0];
        if (s && s.scrollIntoView) s.scrollIntoView({ block: "start", behavior: "smooth" });
        return;
      }
      draw();
    }

    function run(fn) {
      if (busy || typeof fn !== "function") return;
      busy = true;
      drawBar();
      Promise.resolve().then(fn).then(null, function () { /* the page shows its own error */ }).then(function () { busy = false; drawBar(); });
    }

    input.placeholder = t("sb.search_ph");
    input.setAttribute("aria-label", t("sb.search_ph"));
    input.addEventListener("input", draw);
    nav.addEventListener("click", function (e) {
      var b = e.target.closest ? e.target.closest("[data-set-go]") : null;
      if (b) go(b.getAttribute("data-set-go"));
    });
    bar.addEventListener("click", function (e) {
      var b = e.target.closest ? e.target.closest("[data-set-act]") : null;
      if (b && !b.disabled) run(o[b.getAttribute("data-set-act")]);
    });
    foot.addEventListener("click", function (e) {
      var b = e.target.closest ? e.target.closest("[data-set-go]") : null;
      if (b && !b.disabled) {
        go(b.getAttribute("data-set-go"));
        if (root.scrollIntoView) root.scrollIntoView({ block: "start", behavior: "smooth" });
      }
    });
    // the accordion: a closed area opens when its header is clicked (or Enter / Space on it)
    function openFrom(e) {
      if (layout() !== "accordion" || input.value.trim()) return;
      var h = e.target.closest ? e.target.closest(".card-h") : null, s = h && h.parentElement;
      if (!s || secs.indexOf(s) < 0 || !s.classList.contains("set-shut")) return;
      if (e.type === "keydown" && e.key !== "Enter" && e.key !== " ") return;
      e.preventDefault();
      go(s.getAttribute("data-sec"));
    }
    content.addEventListener("click", openFrom);
    content.addEventListener("keydown", openFrom);
    // Advanced mode and similar switches of the page show or hide whole sections; the layout changes the navigation
    try {
      new g.MutationObserver(draw).observe(d.body, { attributes: true, attributeFilter: ["class"] });
      new g.MutationObserver(draw).observe(d.documentElement, { attributes: true, attributeFilter: ["data-layout"] });
    } catch (e) { /* refresh() still works */ }
    draw();

    return {
      set: function (isDirty, isApplied) { dirty = !!isDirty; applied = !!isApplied; drawBar(); },
      refresh: function () { input.placeholder = t("sb.search_ph"); input.setAttribute("aria-label", t("sb.search_ph")); draw(); },
      go: go,
      current: function () { return cur; }
    };
  }

  AB.setshell = { state: state, matches: matches, mount: mount, layoutOf: layoutOf, ICONS: Object.keys(ICONS) };
})(window);
