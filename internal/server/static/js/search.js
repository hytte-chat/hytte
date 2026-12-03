// On-device search (Phase 11): query parsing and matching. The server has
// no plaintext, so the browser searches what it has decrypted (see the
// index in app.js). No DOM, no network: shared with the tests.
//
// Query: words and "exact phrases" (all must appear, any case, accents
// ignored) plus filters:
//   from:alice        author (username or display name)
//   in:#general       channel; in:@bob a DM with bob; in:general works too
//   has:file|link|image
//   before:2026-11-01 after:2026-10 during:2026-11 (YYYY, YYYY-MM, YYYY-MM-DD)
//   is:thread         replies in threads only
//   mentions:me       messages that mention you
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.Search = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var FILTERS = ["from", "in", "has", "before", "after", "during", "is", "mentions"];
  var HAS = ["file", "link", "image"];
  var MAX_RESULTS = 200;

  // fold lowercases and drops accents, so "Über" finds "uber" and vice versa.
  function fold(s) {
    s = String(s || "").toLowerCase();
    return s.normalize ? s.normalize("NFD").replace(/[̀-ͯ]/g, "") : s;
  }

  // dateRange turns YYYY, YYYY-MM or YYYY-MM-DD into [start, end) in local
  // time (ms), or null.
  function dateRange(v) {
    var m = /^(\d{4})(?:-(\d{1,2})(?:-(\d{1,2}))?)?$/.exec(v || "");
    if (!m) return null;
    var y = Number(m[1]), mo = m[2] ? Number(m[2]) - 1 : 0, d = m[3] ? Number(m[3]) : 1;
    if (mo < 0 || mo > 11 || d < 1 || d > 31) return null;
    var start = new Date(y, mo, d);
    var end = m[3] ? new Date(y, mo, d + 1) : m[2] ? new Date(y, mo + 1, 1) : new Date(y + 1, 0, 1);
    return [start.getTime(), end.getTime()];
  }

  // parse splits a query into terms and filters. Unknown "x:y" stays text;
  // invalid filter values are reported in errors.
  function parse(q) {
    var out = { terms: [], from: [], in: [], has: [], after: 0, before: 0, thread: false, mentions: false, errors: [] };
    var re = /(\w+):("[^"]*"?|\S+)|"([^"]*)"?|(\S+)/g;
    var m;
    while ((m = re.exec(String(q || "")))) {
      if (m[1] && FILTERS.indexOf(m[1].toLowerCase()) >= 0) {
        var key = m[1].toLowerCase();
        var val = m[2].replace(/^"|"$/g, "");
        if (!val) continue;
        switch (key) {
          case "from": out.from.push(val.replace(/^@/, "")); break;
          case "in": out.in.push(val); break;
          case "has":
            if (HAS.indexOf(val.toLowerCase()) >= 0) out.has.push(val.toLowerCase());
            else out.errors.push("has: takes file, link or image");
            break;
          case "is":
            if (val.toLowerCase() === "thread") out.thread = true;
            else out.errors.push("is: takes thread");
            break;
          case "mentions":
            if (val.toLowerCase() === "me") out.mentions = true;
            else out.errors.push("mentions: takes me");
            break;
          default: {
            var r = dateRange(val);
            if (!r) { out.errors.push(key + ": takes a date like 2026-11-30, 2026-11 or 2026"); break; }
            if (key === "after") out.after = Math.max(out.after, r[1]);
            if (key === "before") out.before = out.before ? Math.min(out.before, r[0]) : r[0];
            if (key === "during") {
              out.after = Math.max(out.after, r[0]);
              out.before = out.before ? Math.min(out.before, r[1]) : r[1];
            }
          }
        }
        continue;
      }
      var t = m[3] !== undefined ? m[3] : m[0];
      t = fold(t).trim();
      if (t) out.terms.push(t);
    }
    return out;
  }

  // empty reports whether a parsed query asks for nothing at all.
  function empty(p) {
    return !p.terms.length && !p.from.length && !p.in.length && !p.has.length &&
      !p.after && !p.before && !p.thread && !p.mentions;
  }

  // matches tests one document against a parsed query.
  //   doc = { id, c (channel), p (parent), a (author), ts (ms), t (text),
  //           f (has file), i (has image), l (has link) }
  //   ctx = { author(doc, name) -> bool, channel(doc, spec) -> bool,
  //           mentionsMe(doc) -> bool }
  function matches(doc, p, ctx) {
    if (p.after && !(doc.ts >= p.after)) return false;
    if (p.before && !(doc.ts < p.before)) return false;
    if (p.thread && !doc.p) return false;
    for (var h = 0; h < p.has.length; h++) {
      var flag = p.has[h] === "file" ? doc.f : p.has[h] === "image" ? doc.i : doc.l;
      if (!flag) return false;
    }
    if (p.from.length && !p.from.some(function (n) { return ctx.author(doc, n); })) return false;
    if (p.in.length && !p.in.some(function (n) { return ctx.channel(doc, n); })) return false;
    if (p.terms.length) {
      var text = doc._f;
      if (text === undefined) text = doc._f = fold(doc.t);
      for (var i = 0; i < p.terms.length; i++) if (text.indexOf(p.terms[i]) < 0) return false;
    }
    if (p.mentions && !ctx.mentionsMe(doc)) return false;
    return true;
  }

  // run searches docs (any iterable), newest first.
  function run(docs, p, ctx, limit) {
    var hits = [];
    var total = 0;
    var it = docs[Symbol.iterator] ? docs : [];
    for (var d of it) {
      if (!matches(d, p, ctx)) continue;
      total++;
      hits.push(d);
    }
    hits.sort(function (a, b) { return b.ts - a.ts || b.id - a.id; });
    return { hits: hits.slice(0, limit || MAX_RESULTS), total: total };
  }

  // snippet cuts text around the first hit and marks the terms:
  // [{ text, hit }] segments to render safely.
  function snippet(text, terms, max) {
    text = String(text || "").replace(/\s+/g, " ").trim();
    max = max || 180;
    var folded = fold(text);
    // Folding keeps positions for almost all text (an accented letter
    // becomes its base letter). Where it doesn't, show the text unmarked.
    if (folded.length !== text.length) {
      return [{ text: text.slice(0, max) + (text.length > max ? "…" : ""), hit: false }];
    }
    var ranges = [];
    (terms || []).forEach(function (t) {
      if (!t) return;
      var i = folded.indexOf(t);
      while (i >= 0) {
        ranges.push([i, i + t.length]);
        i = folded.indexOf(t, i + t.length);
      }
    });
    ranges.sort(function (a, b) { return a[0] - b[0]; });
    var merged = [];
    ranges.forEach(function (r) {
      var last = merged[merged.length - 1];
      if (last && r[0] <= last[1]) last[1] = Math.max(last[1], r[1]);
      else merged.push(r.slice());
    });
    var start = 0;
    if (merged.length && merged[0][0] > max / 3) start = Math.max(0, merged[0][0] - Math.floor(max / 3));
    var end = Math.min(text.length, start + max);
    var segs = [];
    var at = start;
    merged.forEach(function (r) {
      var a = Math.max(r[0], start), b = Math.min(r[1], end);
      if (b <= a) return;
      if (a > at) segs.push({ text: text.slice(at, a), hit: false });
      segs.push({ text: text.slice(a, b), hit: true });
      at = b;
    });
    if (at < end) segs.push({ text: text.slice(at, end), hit: false });
    if (start > 0) segs.unshift({ text: "…", hit: false });
    if (end < text.length) segs.push({ text: "…", hit: false });
    return segs;
  }

  // flags derives the has: flags from a decrypted payload.
  //   text, attachments [{ type, ... }], inline images map, link previews
  function flags(text, att, imgs, prev) {
    att = att || [];
    var image = att.some(function (a) { return /^image\//.test((a && (a.type || a.mime)) || ""); }) ||
      Object.keys(imgs || {}).length > 0 || /!\[[^\]]*\]\([^)]+\)/.test(text || "");
    return {
      f: att.length > 0,
      i: image,
      l: (prev || []).length > 0 || /\bhttps?:\/\/\S/i.test(text || ""),
    };
  }

  // suggestKey returns the filter being typed at the end of value
  // ("from" / "in" with its partial value), for autocomplete.
  function suggestKey(value) {
    var m = /(?:^|\s)(from|in):(\S*)$/i.exec(value || "");
    return m ? { key: m[1].toLowerCase(), partial: m[2], start: value.length - m[2].length } : null;
  }

  return {
    FILTERS: FILTERS,
    MAX_RESULTS: MAX_RESULTS,
    fold: fold,
    dateRange: dateRange,
    parse: parse,
    empty: empty,
    matches: matches,
    run: run,
    snippet: snippet,
    flags: flags,
    suggestKey: suggestKey,
  };
});
