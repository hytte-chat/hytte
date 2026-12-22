// Notification rules (Phase 8), shared by the app and the service worker:
// which messages notify, and how. No DOM, no network.
//
// Levels: "all" · "mentions" (mentions, DMs, group DMs, followed threads,
// keywords) · "nothing". A channel can override the account level.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.NotifyRules = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var LEVELS = ["all", "mentions", "nothing"];
  var MENTION_RE = /(^|[^\w@])@([A-Za-z0-9_-]{1,32})\b/g;
  var MAX_KEYWORDS = 50;
  var MAX_KEYWORD_LEN = 64;

  function effectiveLevel(account, override) {
    if (LEVELS.indexOf(override) >= 0) return override;
    return LEVELS.indexOf(account) >= 0 ? account : "mentions";
  }

  // mentions reports whether text addresses me: @me, @channel, @all, or
  // @here when here is true (the user is active right now). broadcast
  // false: @channel/@all/@here don't count (the server lets only admins'
  // notify, and the author isn't one). groups: handles of the user groups
  // I'm in (1.3); @handle of one counts whatever the broadcast setting.
  function mentions(text, me, here, broadcast, groups) {
    if (!text || !me) return false;
    me = String(me).toLowerCase();
    var mine = Object.create(null);
    (Array.isArray(groups) ? groups : []).forEach(function (g) { if (typeof g === "string") mine[g.toLowerCase()] = true; });
    var re = new RegExp(MENTION_RE.source, "g");
    var m;
    while ((m = re.exec(text))) {
      var n = m[2].toLowerCase();
      if (n === me || mine[n] === true) return true;
      if (broadcast === false) continue;
      if (n === "channel" || n === "all") return true;
      if (n === "here" && here) return true;
    }
    return false;
  }

  // parseKeywords turns what the user typed (one per line or comma
  // separated) into a clean list.
  function parseKeywords(text) {
    var out = [], seen = {};
    String(text || "").split(/[\n,]/).forEach(function (w) {
      w = w.trim().replace(/\s+/g, " ");
      var k = w.toLowerCase();
      if (!w || w.length > MAX_KEYWORD_LEN || seen[k] || out.length >= MAX_KEYWORDS) return;
      seen[k] = true;
      out.push(w);
    });
    return out;
  }

  function escapeRE(s) { return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"); }

  var wordChar = "[\\p{L}\\p{N}_]";
  var unicode = (function () { try { new RegExp(wordChar, "u"); return true; } catch (e) { return false; } })();

  // keywordHit returns the first keyword found in text as a whole word,
  // case-insensitively, or "".
  function keywordHit(text, keywords) {
    if (!text || !keywords || !keywords.length) return "";
    for (var i = 0; i < keywords.length; i++) {
      var k = keywords[i];
      if (!k) continue;
      var re = unicode
        ? new RegExp("(^|[^\\p{L}\\p{N}_])" + escapeRE(k) + "(?=$|[^\\p{L}\\p{N}_])", "iu")
        : new RegExp("(^|\\W)" + escapeRE(k) + "(?=$|\\W)", "i");
      if (re.test(text)) return k;
    }
    return "";
  }

  // decide: "loud" (notify with content and sound), "quiet" (only the silent
  // per-conversation summary, for push), or "none".
  //   o = { level, direct (DM or group DM), follows, mentioned, keyword }
  function decide(o) {
    if (o.level === "nothing") return "none";
    if (o.level === "all" || o.direct || o.follows || o.mentioned || o.keyword) return "loud";
    return "quiet";
  }

  // preview is a short plain-text version of a markdown message.
  function preview(text, max) {
    return String(text || "")
      .replace(/```[\s\S]*?(```|$)/g, "[code]")
      .replace(/!\[[^\]]*\]\([^)]*\)/g, "[image]")
      .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
      .replace(/[`*_>#~|]/g, "")
      .replace(/\s+/g, " ")
      .trim()
      .slice(0, max || 140);
  }

  function parseHHMM(s) {
    if (typeof s !== "string" || s.length !== 5 || s.charAt(2) !== ":") return -1;
    var h = Number(s.slice(0, 2)), m = Number(s.slice(3, 5));
    if (!Number.isInteger(h) || !Number.isInteger(m) || h < 0 || h > 23 || m < 0 || m > 59) return -1;
    return h * 60 + m;
  }

  function minutesInTZ(nowMs, tz) {
    var d = new Date(nowMs);
    if (tz) {
      try {
        var parts = new Intl.DateTimeFormat("en-GB", { timeZone: tz, hour: "2-digit", minute: "2-digit", hour12: false }).formatToParts(d);
        var h = 0, m = 0;
        for (var i = 0; i < parts.length; i++) {
          if (parts[i].type === "hour") h = Number(parts[i].value) % 24;
          if (parts[i].type === "minute") m = Number(parts[i].value);
        }
        return h * 60 + m;
      } catch (_) { /* fall back to UTC/local below */ }
    }
    return d.getUTCHours() * 60 + d.getUTCMinutes();
  }

  // isMutedNow reports whether DND snooze or scheduled quiet hours suppress
  // notifications at nowMs (defaults to Date.now()).
  function isMutedNow(settings, nowMs) {
    if (!settings) return false;
    var now = nowMs != null ? Number(nowMs) : Date.now();
    if (settings.dndUntil > 0 && now < settings.dndUntil) return true;
    var qh = settings.quietHours;
    if (qh && qh.enabled) {
      var start = parseHHMM(qh.start);
      var end = parseHHMM(qh.end);
      if (start < 0 || end < 0 || start === end) return false;
      var cur = minutesInTZ(now, qh.tz || "");
      if (start < end) return cur >= start && cur < end;
      return cur >= start || cur < end;
    }
    return false;
  }

  return {
    LEVELS: LEVELS,
    effectiveLevel: effectiveLevel,
    mentions: mentions,
    parseKeywords: parseKeywords,
    keywordHit: keywordHit,
    decide: decide,
    preview: preview,
    isMutedNow: isMutedNow,
  };
});
