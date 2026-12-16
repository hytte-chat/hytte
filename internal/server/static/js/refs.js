// Message permalink helpers (Phase 1.1): build, parse, and extract
// same-origin hytte message links outside code blocks. Pure JS (no DOM, no
// network), so the same file runs in the browser and under `node --test`.
//
// Canonical permalink format (uses URL fragment so IDs stay out of HTTP logs):
//   Channel message: https://<host>/#c/<channelId>/m/<msgId>
//   Thread reply:    https://<host>/#c/<channelId>/t/<rootId>/m/<msgId>
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteRefs = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var MAX_REFS = 4;

  // buildPermalink builds the canonical fragment permalink for a message.
  function buildPermalink(origin, channelId, msgId, parentId) {
    var base = String(origin || "").replace(/\/+$/, "");
    var c = Number(channelId) || 0;
    var m = Number(msgId) || 0;
    var p = Number(parentId) || 0;
    if (c <= 0 || m <= 0) return "";
    if (p > 0) return base + "/#c/" + c + "/t/" + p + "/m/" + m;
    return base + "/#c/" + c + "/m/" + m;
  }

  // parseHashRef parses a fragment string (#c/<id>/m/<msgId> or #c/<id>/t/<rootId>/m/<msgId>,
  // also accepting an optional leading slash like #/c/...).
  function parseHashRef(hash) {
    var h = String(hash || "");
    var m = /^#\/?c\/(\d+)(?:\/t\/(\d+))?\/m\/(\d+)$/.exec(h);
    if (!m) return null;
    var ch = Number(m[1]), parent = m[2] ? Number(m[2]) : 0, id = Number(m[3]);
    if (ch <= 0 || id <= 0 || (m[2] && parent <= 0)) return null;
    return { channel: ch, parent: parent, id: id };
  }

  // parsePermalink parses a full or relative URL if it belongs to origin and
  // points to a hytte message permalink.
  function parsePermalink(raw, origin) {
    if (!raw || typeof raw !== "string") return null;
    var s = raw.trim();
    if (!s) return null;
    if (s.charAt(0) === "#") {
      var direct = parseHashRef(s);
      return direct ? { channel: direct.channel, parent: direct.parent, id: direct.id, url: s } : null;
    }
    var u, base;
    try {
      base = origin ? new URL(origin) : null;
      u = base ? new URL(s, base) : new URL(s);
    } catch (e) {
      return null;
    }
    if (u.protocol !== "http:" && u.protocol !== "https:") return null;
    if (base && u.origin !== base.origin) return null;
    if (u.pathname !== "/" && u.pathname !== "") return null;
    var ref = parseHashRef(u.hash);
    if (!ref) return null;
    return { channel: ref.channel, parent: ref.parent, id: ref.id, url: u.href };
  }

  function stripCode(text) {
    return String(text || "")
      .replace(/^ {0,3}(`{3,}|~{3,})[^\n]*\n[\s\S]*?(?:\n {0,3}\1[^\n]*(?:\n|$)|$)/gm, "\n")
      .replace(/(`+)[\s\S]*?\1/g, " ");
  }

  function trimURL(u) {
    for (;;) {
      var t = u.replace(/[.,;:!?'"*_~]+$/, "");
      if (/\)$/.test(t) && (t.match(/\(/g) || []).length < (t.match(/\)/g) || []).length) t = t.slice(0, -1);
      if (t === u) return u;
      u = t;
    }
  }

  // extractPermalinks finds up to MAX_REFS unique same-origin hytte message
  // permalinks in text (outside fenced/inline code), preserving order.
  function extractPermalinks(text, origin) {
    if (!text || !origin) return [];
    var src = stripCode(text);
    var out = [], seen = {};
    var add = function (raw) {
      if (out.length >= MAX_REFS) return;
      var ref = parsePermalink(raw, origin);
      if (!ref || seen[ref.id]) return;
      seen[ref.id] = true;
      out.push(ref);
    };
    var md = /(!?)\[[^\]\n]*\]\(\s*<?(https?:\/\/[^\s)>]+)>?(?:\s+"[^"]*")?\s*\)/g;
    var m;
    while ((m = md.exec(src))) {
      if (!m[1]) add(m[2]);
    }
    var rest = src.replace(md, function (all) { return " ".repeat(all.length); });
    var bare = /https?:\/\/[^\s<>"'`\]]+/g;
    while ((m = bare.exec(rest))) {
      add(trimURL(m[0]));
    }
    return out;
  }

  return {
    MAX_REFS: MAX_REFS,
    buildPermalink: buildPermalink,
    parseHashRef: parseHashRef,
    parsePermalink: parsePermalink,
    extractPermalinks: extractPermalinks,
  };
});
