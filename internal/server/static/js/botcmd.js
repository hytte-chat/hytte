// Bot slash commands and interactive messages (1.3, Phase 6). Pure JS (no
// DOM, no network), so the same file runs in the browser and under
// `node --test`.
//
// A command ("/deploy prod") or a click on a bot message's button is
// sealed to the bot's identity key and signed with the person's own key
// (E2E.sealTo): the server relays it to the bot without storing it, and
// the bot checks the signature against its pinned key for that person.
// Bots answer with a normal message (which may carry buttons) or with an
// ephemeral reply sealed to the person, shown only to them.
//
// Command: { bot, name, description, usage, label } where label is "/name",
// or "/name@bot" when the name clashes with a built-in or another bot's.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteBotCmd = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var NAME_RE = /^[a-z0-9_-]{1,32}$/;
  var LINE_RE = /^\/([a-z0-9_-]{1,32})(?:@([A-Za-z0-9_.-]{1,64}))?(?:\s+([\s\S]*))?$/i;
  var MAX_AGE_MS = 2 * 60 * 1000;
  var MAX_BUTTONS = 15, PER_ROW = 5, MAX_OPTIONS = 25;
  var STYLES = { primary: 1, danger: 1, default: 1 };

  function str(v, max) {
    return typeof v === "string" ? v.replace(/\s+/g, " ").trim().slice(0, max) : "";
  }

  // index(byBot, botsHere, builtins) -> sorted commands offered in a
  // conversation. byBot: { bot: [{ name, description, usage }] } (hello
  // botCommands); botsHere: bots that can be reached there; builtins:
  // client commands ("poll", "giphy") that win over bare bot names.
  function index(byBot, botsHere, builtins) {
    var count = Object.create(null);
    var out = [];
    (botsHere || []).forEach(function (bot) {
      var list = byBot && Object.prototype.hasOwnProperty.call(byBot, bot) ? byBot[bot] : null;
      if (!Array.isArray(list)) return;
      list.forEach(function (c) {
        if (!c || typeof c.name !== "string" || !NAME_RE.test(c.name)) return;
        count[c.name] = (count[c.name] || 0) + 1;
        out.push({ bot: bot, name: c.name, description: str(c.description, 100), usage: str(c.usage, 100) });
      });
    });
    var builtin = Object.create(null);
    (builtins || []).forEach(function (b) { builtin[b] = true; });
    out.forEach(function (c) {
      c.label = "/" + c.name + (count[c.name] > 1 || builtin[c.name] ? "@" + c.bot : "");
    });
    out.sort(function (a, b) { return a.name.localeCompare(b.name) || a.bot.localeCompare(b.bot); });
    return out;
  }

  // parse(text, commands, builtins) -> null (not a bot command: built-in or
  // plain text), { command, args } or { error }.
  function parse(text, commands, builtins) {
    var m = LINE_RE.exec(String(text || "").trim());
    if (!m) return null;
    var name = m[1].toLowerCase(), bot = m[2] ? m[2].toLowerCase() : "", args = (m[3] || "").trim();
    if (!bot && (builtins || []).indexOf(name) >= 0) return null;
    var hits = (commands || []).filter(function (c) {
      return c.name === name && (!bot || c.bot.toLowerCase() === bot);
    });
    if (hits.length === 1) return { command: hits[0], args: args };
    if (hits.length > 1) {
      return { error: "Several bots here have /" + name + ": use " + hits.map(function (c) { return "/" + c.name + "@" + c.bot; }).join(" or ") };
    }
    if (bot) return { error: "@" + bot + " has no /" + name + " command here" };
    return null;
  }

  // suggest(query, commands) -> up to 8 commands whose label starts with
  // "/" + query (then those containing it).
  function suggest(query, commands) {
    var q = String(query || "").toLowerCase();
    var scored = [];
    (commands || []).forEach(function (c) {
      var l = c.label.slice(1).toLowerCase();
      var at = l.indexOf(q);
      if (at < 0) return;
      scored.push({ c: c, s: at === 0 ? 0 : 1 });
    });
    scored.sort(function (a, b) { return a.s - b.s || a.c.label.localeCompare(b.c.label); });
    return scored.slice(0, 8).map(function (x) { return x.c; });
  }

  // layout(ui) -> { rows: [[button]], select } within the limits, or null.
  // Anything malformed is dropped rather than shown half-right.
  function layout(ui) {
    if (!ui || typeof ui !== "object" || Array.isArray(ui)) return null;
    var buttons = [];
    if (Array.isArray(ui.buttons)) {
      if (ui.buttons.length > MAX_BUTTONS) return null;
      for (var i = 0; i < ui.buttons.length; i++) {
        var b = ui.buttons[i] || {};
        var id = str(b.id, 64), label = str(b.label, 80);
        if (!id || !label) return null;
        buttons.push({
          id: id, label: label,
          style: STYLES[b.style] ? b.style : "default",
          confirm: str(b.confirm, 200),
        });
      }
    }
    var select = null;
    if (ui.select && typeof ui.select === "object") {
      var s = ui.select;
      if (!Array.isArray(s.options) || !s.options.length || s.options.length > MAX_OPTIONS || !str(s.id, 64)) return null;
      var opts = [];
      for (var j = 0; j < s.options.length; j++) {
        var o = s.options[j] || {};
        var v = typeof o.value === "string" ? o.value.slice(0, 100) : "";
        if (!v) return null;
        opts.push({ value: v, label: str(o.label, 80) || v });
      }
      select = { id: str(s.id, 64), placeholder: str(s.placeholder, 80) || "Choose…", options: opts };
    }
    if (!buttons.length && !select) return null;
    var rows = [];
    for (var k = 0; k < buttons.length; k += PER_ROW) rows.push(buttons.slice(k, k + PER_ROW));
    return { rows: rows, select: select };
  }

  function nonce() {
    var b = new Uint8Array(16);
    globalThis.crypto.getRandomValues(b);
    return Array.prototype.map.call(b, function (x) { return (x < 16 ? "0" : "") + x.toString(16); }).join("");
  }

  // Bodies sealed for the bot (pkg/client botcmd.go commandBody, interactionBody).
  function commandBody(cmd, args, channel, parent, now) {
    return JSON.stringify({ cmd: cmd, args: args || "", channel: channel, parent: parent || 0, ts: now, nonce: nonce() });
  }

  function interactionBody(msg, action, value, channel, now) {
    var b = { msg: msg, action: action, channel: channel, ts: now, nonce: nonce() };
    if (value) b.value = value;
    return JSON.stringify(b);
  }

  // ephemeral(body, ev, now) -> text of a sealed ephemeral reply, or null
  // when it was meant for another conversation or is stale.
  function ephemeral(body, ev, now) {
    var b;
    try { b = JSON.parse(body); } catch (_) { return null; }
    if (!b || typeof b.t !== "string" || b.channel !== ev.channel || (b.parent || 0) !== (ev.parent || 0)) return null;
    if (typeof b.ts !== "number" || Math.abs(now - b.ts) > MAX_AGE_MS) return null;
    return b.t.slice(0, 4000);
  }

  return {
    MAX_AGE_MS: MAX_AGE_MS,
    index: index,
    parse: parse,
    suggest: suggest,
    layout: layout,
    commandBody: commandBody,
    interactionBody: interactionBody,
    ephemeral: ephemeral,
  };
});
