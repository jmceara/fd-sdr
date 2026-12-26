/* Plot kit: the dialog that renames a dongle (the serial in its EEPROM and, if wanted, the manufacturer and product texts).
 * The work is done by the server (package eeprom of the SDR library: rtl_eeprom, the free test, the backup, the read-back);
 * this file is the part a person sees, the same in every application:
 *
 *   AB.identity.status()          promise of {available, os, hint, pending}: whether rtl_eeprom exists (cached 20 s)
 *   AB.identity.open(o)           the dialog for one dongle; promise of {renamed, serial} when it closes.
 *                                 o = {index, serial, name, base?}; base defaults to "devices/identity"
 *   AB.identity.validate(f, ctx)  pure: {errors, changed, final, ready} for the form f = {serial, manufacturer, product,
 *                                 confirm, ack} given ctx = {taken: [serials of the other dongles], current: {...}}
 *   AB.identity.nextSerial(taken) pure: an 8-digit serial nobody has
 *   AB.identity.busyText(b)       pure: one reason why a dongle is busy, as a sentence
 *
 * The order of the dialog is the order of the safeguards: first the server proves that the dongle is free (nothing
 * else is asked before), then the risks are said plainly and the person types the serial the dongle will have, and only
 * then is the EEPROM written. It reads AB.api (get, post), AB.t and AB.lsGet nowhere: nothing is remembered.
 */
(function (g) {
  "use strict";
  var AB = (g.AB = g.AB || {});
  var d = g.document;

  var SERIAL = /^[A-Za-z0-9]{1,8}$/;
  var TEXT = /^[A-Za-z0-9._-]([A-Za-z0-9 ._-]{0,22}[A-Za-z0-9._-])?$/;

  // The keys are written in full so a tool can find every one that is used.
  var RISKS = ["identity.risk_eeprom", "identity.risk_replug", "identity.risk_other", "identity.risk_undo"];
  var HINTS = { windows: "identity.hint_windows", linux: "identity.hint_linux", darwin: "identity.hint_darwin" };
  var ERRORS = {
    no_tool: "identity.err_no_tool", not_found: "identity.err_not_found", mismatch: "identity.err_mismatch", busy: "identity.err_busy",
    bad_token: "identity.err_bad_token", confirm: "identity.err_confirm", serial_used: "identity.err_serial_used",
    no_change: "identity.err_no_change", bad_serial: "identity.err_bad_serial", bad_text: "identity.err_bad_text",
    failed: "identity.err_failed", not_rtlsdr: "identity.err_not_rtlsdr", no_eeprom: "identity.err_no_eeprom"
  };

  function t(k, p) { return AB.t ? AB.t(k, p) : k; }
  function esc(s) {
    return String(s === undefined || s === null ? "" : s).replace(/[&<>"']/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]; });
  }

  // nextSerial: the first 8-digit serial from 00000002 that none of the attached dongles has (identical dongles all ship with 00000001).
  function nextSerial(taken) {
    var used = {};
    (taken || []).forEach(function (s) { used[String(s).toLowerCase()] = true; });
    for (var n = 2; n < 100000000; n++) {
      var s = String(n);
      s = "00000000".slice(s.length) + s;
      if (!used[s]) return s;
    }
    return "";
  }

  // validate: what is wrong with the form, whether anything would change, the serial the dongle will have (what the
  // person must type to confirm) and whether Write may be pressed.
  function validate(f, ctx) {
    var cur = (ctx && ctx.current) || {}, taken = ((ctx && ctx.taken) || []).map(function (s) { return String(s).toLowerCase(); });
    var errors = {}, serial = String(f.serial || "").trim(), man = String(f.manufacturer || "").trim(), prod = String(f.product || "").trim();
    if (serial && !SERIAL.test(serial)) errors.serial = "identity.err_serial";
    else if (serial && taken.indexOf(serial.toLowerCase()) >= 0) errors.serial = "identity.err_taken";
    if (man && !TEXT.test(man)) errors.manufacturer = "identity.err_text";
    if (prod && !TEXT.test(prod)) errors.product = "identity.err_text";
    var changed = (!!serial && serial !== cur.serial) || (!!man && man !== cur.manufacturer) || (!!prod && prod !== cur.product);
    var final = serial || cur.serial || "";
    var ready = !Object.keys(errors).length && changed && !!final && f.confirm === final && !!f.ack;
    return { errors: errors, changed: changed, final: final, ready: ready };
  }

  // busyText: one reason of GET check's busy list.
  function busyText(b) {
    if (b.kind === "claim") return t("identity.busy_claim", { owner: b.owner || t("identity.other_module") });
    if (b.kind === "process") return t("identity.busy_process", { name: b.owner, pid: b.pid });
    return t("identity.busy_open", { detail: b.detail || "" });
  }

  var cached = null;
  function status(base) {
    var now = Date.now();
    if (cached && now - cached.at < 20000) return cached.p;
    var p = AB.api.get((base || "devices/identity") + "/status");
    cached = { at: now, p: p };
    p.then(null, function () { cached = null; });
    return p;
  }

  function message(e) {
    return (e && e.body && e.body.message) || (e && e.message) || "";
  }

  function osHint(st) {
    return t(HINTS[st && st.os] || HINTS.linux);
  }

  AB.identity = { status: status, validate: validate, nextSerial: nextSerial, busyText: busyText, SERIAL: SERIAL, TEXT: TEXT };
  var dlg = null;

  function ensure() {
    if (dlg) return dlg;
    if (!d || !d.createElement) throw new Error("identity: no document");
    dlg = d.createElement("dialog");
    dlg.className = "modal idn";
    dlg.setAttribute("aria-labelledby", "idnTitle");
    d.body.appendChild(dlg);
    return dlg;
  }

  function open(o) {
    var base = o.base || "devices/identity";
    var dialog = ensure();
    var done = { renamed: false, serial: "" };
    var ticket = null, ctx = null, result = null, busy = false;

    return new Promise(function (resolve) {
      function close() {
        if (dialog.open) dialog.close();
        cached = null;
        resolve(done);
      }
      dialog.oncancel = function (e) { e.preventDefault(); if (!busy) close(); };
      dialog.onclose = function () { resolve(done); };

      function frame(title, body, foot) {
        dialog.innerHTML = '<div class="card-h"><h3 id="idnTitle">' + esc(title) + '</h3></div><div class="card-b idn-b">' + body +
          '</div><div class="foot">' + foot + "</div>";
        var x = dialog.querySelector("[data-idn=close]");
        if (x) x.addEventListener("click", function () { if (!busy) close(); });
      }
      var btnClose = function (label) { return '<button type="button" class="btn sm" data-idn="close">' + esc(label || t("identity.close")) + "</button>"; };
      var who = function () { return t("identity.who", { name: o.name || "RTL-SDR", serial: o.serial || "—", index: o.index }); };
      var wait = function (key) { frame(t("identity.title"), '<p class="muted">' + esc(t(key)) + "</p>", ""); };

      function fail(e) {
        busy = false;
        var code = (e && e.code) || "";
        var text = ERRORS[code] ? t(ERRORS[code]) : "";
        frame(t("identity.title"), '<p class="parse err" role="alert">' + esc(text || t("identity.failed")) + "</p>" +
          (message(e) ? '<p class="small mono">' + esc(message(e)) + "</p>" : ""), btnClose());
      }

      function noTool(st) {
        frame(t("identity.title"), "<p>" + esc(who()) + '</p><div class="parse warn" role="alert"><b>' + esc(t("identity.no_tool")) + "</b><br>" +
          esc(osHint(st)) + "</div>", btnClose());
      }

      function check(release) {
        wait("identity.checking");
        busy = true;
        AB.api.post(base + "/check", { index: o.index, serial: o.serial || "", release: !!release }).then(function (r) {
          busy = false;
          if (!r.free) return refused(r);
          ticket = r.token;
          ctx = { taken: r.taken || [], current: r.current || {} };
          form({ serial: nextSerial(ctx.taken), manufacturer: "", product: "", confirm: "", ack: false });
        }, function (e) {
          if (e && e.code === "no_tool") { status(base).then(noTool, function () { fail(e); }); return; }
          fail(e);
        });
      }

      function refused(r) {
        var rows = (r.busy || []).map(function (b) { return "<li>" + esc(busyText(b)) + "</li>"; }).join("");
        var foot = btnClose();
        if (r.can_release) foot = '<button type="button" class="btn sm primary" data-idn="release">' + esc(t("identity.release")) + "</button>" + foot;
        else foot = '<button type="button" class="btn sm" data-idn="again">' + esc(t("identity.again")) + "</button>" + foot;
        frame(t("identity.title"), "<p>" + esc(who()) + '</p><div class="parse err" role="alert"><b>' + esc(t("identity.busy")) + "</b><ul>" + rows +
          "</ul></div><p>" + esc(t(r.can_release ? "identity.busy_ours" : "identity.busy_hint")) + "</p>", foot);
        var rel = dialog.querySelector("[data-idn=release]"), again = dialog.querySelector("[data-idn=again]");
        if (rel) rel.addEventListener("click", function () { check(true); });
        if (again) again.addEventListener("click", function () { check(false); });
      }

      function form(f) {
        var cur = ctx.current;
        var risks = RISKS.map(function (k) { return "<li>" + esc(t(k)) + "</li>"; }).join("");
        var body = "<p>" + esc(who()) + "</p>" +
          '<dl class="kv"><dt>' + esc(t("identity.cur_serial")) + '</dt><dd class="mono">' + esc(cur.serial) + "</dd><dt>" + esc(t("identity.cur_manufacturer")) +
          "</dt><dd>" + esc(cur.manufacturer) + "</dd><dt>" + esc(t("identity.cur_product")) + "</dt><dd>" + esc(cur.product) + "</dd></dl>" +
          '<div class="field"><label for="idnSerial">' + esc(t("identity.new_serial")) + '</label><input type="text" class="mono" id="idnSerial" maxlength="8" autocomplete="off" spellcheck="false"><span class="hint" id="idnSerialErr"></span></div>' +
          '<div class="field"><label for="idnMan">' + esc(t("identity.new_manufacturer")) + '</label><input type="text" id="idnMan" maxlength="24" autocomplete="off" spellcheck="false" placeholder="' + esc(cur.manufacturer) + '"><span class="hint" id="idnManErr"></span></div>' +
          '<div class="field"><label for="idnProd">' + esc(t("identity.new_product")) + '</label><input type="text" id="idnProd" maxlength="24" autocomplete="off" spellcheck="false" placeholder="' + esc(cur.product) + '"><span class="hint" id="idnProdErr"></span></div>' +
          '<div class="parse warn" role="alert"><b>' + esc(t("identity.risk_title")) + "</b><ul>" + risks + "</ul></div>" +
          '<div class="opt"><label class="toggle" for="idnAck"><input type="checkbox" id="idnAck"><span class="tr"></span><span>' + esc(t("identity.ack")) + "</span></label></div>" +
          '<div class="field"><label for="idnConfirm">' + esc(t("identity.confirm_label")) + '</label><input type="text" class="mono" id="idnConfirm" autocomplete="off" spellcheck="false"><span class="hint">' + esc(t("identity.confirm_hint")) + "</span></div>" +
          '<p class="small muted">' + esc(t("identity.backup_note")) + "</p>";
        frame(t("identity.title"), body, btnClose(t("identity.cancel")) + '<button type="button" class="btn sm danger" data-idn="write" disabled>' + esc(t("identity.write")) + "</button>");
        var $ = function (id) { return dialog.querySelector("#" + id); };
        $("idnSerial").value = f.serial;
        $("idnMan").value = f.manufacturer;
        $("idnProd").value = f.product;
        function sync() {
          f = { serial: $("idnSerial").value, manufacturer: $("idnMan").value, product: $("idnProd").value, confirm: $("idnConfirm").value, ack: $("idnAck").checked };
          var v = validate(f, ctx);
          $("idnSerialErr").textContent = v.errors.serial ? t(v.errors.serial) : "";
          $("idnManErr").textContent = v.errors.manufacturer ? t(v.errors.manufacturer) : "";
          $("idnProdErr").textContent = v.errors.product ? t(v.errors.product) : "";
          dialog.querySelector("[data-idn=write]").disabled = !v.ready || busy;
          return v;
        }
        ["idnSerial", "idnMan", "idnProd", "idnConfirm"].forEach(function (id) { $(id).addEventListener("input", sync); });
        $("idnAck").addEventListener("change", sync);
        sync();
        dialog.querySelector("[data-idn=write]").addEventListener("click", function () {
          var v = sync();
          if (!v.ready) return;
          busy = true;
          wait("identity.writing");
          AB.api.post(base + "/apply", { token: ticket, serial: f.serial.trim(), manufacturer: f.manufacturer.trim(), product: f.product.trim(), confirm: f.confirm }).then(function (r) {
            busy = false;
            result = r;
            done.renamed = true;
            done.serial = r.serial;
            written();
          }, fail);
        });
        $("idnSerial").focus();
      }

      function written(extra) {
        var r = result;
        var body = '<div class="parse ok" role="status"><b>' + esc(t("identity.done")) + "</b></div>" +
          "<p>" + esc(t("identity.done_text", { old: r.old_serial, serial: r.serial })) + "</p>" +
          '<p class="small">' + esc(t("identity.done_backup")) + '<br><span class="mono">' + esc(r.backup) + '</span><br>' + esc(t("identity.done_restore")) +
          '<br><span class="mono">' + esc(r.restore) + "</span></p>" + (extra || "");
        var foot = btnClose();
        if (r.serial !== r.old_serial) foot = '<button type="button" class="btn sm primary" data-idn="verify">' + esc(t("identity.verify")) + "</button>" + foot;
        frame(t("identity.title"), body, foot);
        var v = dialog.querySelector("[data-idn=verify]");
        if (v) v.addEventListener("click", function () {
          v.disabled = true;
          AB.api.post(base + "/verify", { serial: r.serial }).then(function (a) {
            var msg;
            if (a.found && !a.old_present) {
              msg = '<div class="parse ok" role="status">' + esc(t("identity.verified", { serial: r.serial })) + "</div>" +
                ((a.updated || []).length ? '<p class="small">' + esc(t("identity.updated")) + "<br>" + a.updated.map(esc).join("<br>") + "</p>" : "");
            } else if (a.found) {
              msg = '<div class="parse warn" role="status">' + esc(t("identity.verified_dup")) + "</div>";
            } else {
              msg = '<div class="parse warn" role="status">' + esc(t("identity.not_yet")) + "</div>";
            }
            written(msg);
          }, function (e) { v.disabled = false; fail(e); });
        });
      }

      dialog.showModal();
      status(base).then(function (st) {
        if (!st.available) { noTool(st); return; }
        check(false);
      }, fail);
    });
  }

  AB.identity.open = open;
})(window);
