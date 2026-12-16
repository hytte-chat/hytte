// Quick Switcher fuzzy ranking (Phase 1.4). Pure JS (no DOM, no network),
// so it runs in the browser and under `node --test`.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.QuickSwitcher = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  function fold(s) {
    return String(s || "")
      .normalize("NFKD")
      .replace(/[\u0300-\u036f]/g, "")
      .toLowerCase()
      .trim();
  }

  // fuzzyScore returns > 0 when query matches target, higher is better.
  // 0 means no match.
  function fuzzyScore(target, query) {
    var t = fold(target);
    var q = fold(query);
    if (!q) return 1;
    if (!t) return 0;
    if (t === q) return 1000;
    if (t.indexOf(q) === 0) return 800 - Math.min(t.length - q.length, 100);
    var idx = t.indexOf(q);
    if (idx > 0) {
      var prev = t.charAt(idx - 1);
      var boundary = prev === " " || prev === "-" || prev === "_" || prev === "." || prev === "#" || prev === "@";
      return (boundary ? 650 : 500) - Math.min(idx, 100);
    }
    // Ordered character subsequence match.
    var ti = 0, score = 200, streak = 0;
    for (var qi = 0; qi < q.length; qi++) {
      var ch = q.charAt(qi);
      var found = t.indexOf(ch, ti);
      if (found < 0) return 0;
      if (found === ti) {
        streak++;
        score += 12 + streak * 4;
      } else {
        streak = 0;
        var b = found > 0 && /[\s\-_.]/.test(t.charAt(found - 1));
        score += b ? 10 : Math.max(1, 6 - (found - ti));
      }
      ti = found + 1;
    }
    return Math.max(1, score - Math.min(t.length, 60));
  }

  // rank filters and sorts switcher items:
  //   item = { id, kind, label, sub?, keywords?, unread?, mentions?, active? }
  // When query is empty, unread & mentioned items rise to the top.
  function rank(items, query, limit) {
    var q = fold(query).replace(/^[#@]+/, "");
    var max = limit || 12;
    var scored = [];
    for (var i = 0; i < (items || []).length; i++) {
      var it = items[i];
      var s;
      if (!q) {
        s = 100;
        if (it.mentions > 0) s += 300 + Math.min(it.mentions, 50);
        else if (it.unread > 0) s += 200 + Math.min(it.unread, 50);
        if (it.kind === "view") s += 50;
        if (it.active) s -= 20;
      } else {
        s = fuzzyScore(it.label, q);
        if (it.sub) s = Math.max(s, Math.floor(fuzzyScore(it.sub, q) * 0.85));
        if (it.keywords) s = Math.max(s, Math.floor(fuzzyScore(it.keywords, q) * 0.8));
        if (s <= 0) continue;
        if (it.mentions > 0) s += 40;
        else if (it.unread > 0) s += 20;
      }
      scored.push({ item: it, score: s, order: i });
    }
    scored.sort(function (a, b) {
      return (b.score - a.score) || a.item.label.localeCompare(b.item.label) || (a.order - b.order);
    });
    return scored.slice(0, max).map(function (x) { return x.item; });
  }

  return {
    fold: fold,
    fuzzyScore: fuzzyScore,
    rank: rank,
  };
});
