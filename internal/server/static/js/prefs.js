// Sidebar sections & favourites (1.3, Phase 3): the data model and its
// operations. Pure JS (no DOM, no network), so the same file runs in the
// browser and under `node --test`.
//
// The preferences are sealed to the user's own identity key and synced
// through the server, which sees only their size. Changes are made as
// operations, so a save that lost a race against another device is
// replayed on top of that device's version instead of overwriting it.
//
// State: { v: 1, sections: [{ id, name, ids: [channelId…], sort, c }],
//          c: { channels: bool, dms: bool } }
// "fav" is the Favourites section and always exists; a conversation is in
// at most one section; c is "collapsed".
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HyttePrefs = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var FAV = "fav";
  var MAX_SECTIONS = 30;
  var MAX_IDS = 500;
  var MAX_NAME = 40;
  var SORTS = ["manual", "alpha", "recent"];
  var ID_RE = /^[a-z0-9]{1,16}$/;

  function defaults() {
    return { v: 1, sections: [{ id: FAV, name: "Favourites", ids: [], sort: "manual", c: false }], c: { channels: false, dms: false } };
  }

  function cleanName(n) {
    return String(n == null ? "" : n).replace(/[\u0000-\u001f\u007f]/g, " ").replace(/\s+/g, " ").trim().slice(0, MAX_NAME);
  }

  function validID(id) { return typeof id === "number" && Number.isInteger(id) && id > 0; }

  // normalize turns anything (a decrypted blob from any client version)
  // into a valid state.
  function normalize(raw) {
    var out = defaults();
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) return out;
    var seen = new Set();
    var total = 0;
    var secs = Array.isArray(raw.sections) ? raw.sections : [];
    var fav = null;
    var custom = [];
    var ids = new Set();
    secs.forEach(function (s) {
      if (!s || typeof s !== "object" || typeof s.id !== "string" || !ID_RE.test(s.id) || ids.has(s.id)) return;
      if (s.id !== FAV && custom.length >= MAX_SECTIONS) return;
      ids.add(s.id);
      var list = [];
      (Array.isArray(s.ids) ? s.ids : []).forEach(function (id) {
        if (validID(id) && !seen.has(id) && total < MAX_IDS) { seen.add(id); list.push(id); total++; }
      });
      var sec = {
        id: s.id,
        name: s.id === FAV ? "Favourites" : cleanName(s.name) || "Section",
        ids: list,
        sort: SORTS.indexOf(s.sort) >= 0 ? s.sort : "manual",
        c: s.c === true,
      };
      if (s.id === FAV) fav = sec; else custom.push(sec);
    });
    out.sections = [fav || out.sections[0]].concat(custom);
    if (raw.c && typeof raw.c === "object") {
      out.c.channels = raw.c.channels === true;
      out.c.dms = raw.c.dms === true;
    }
    return out;
  }

  function clone(st) { return JSON.parse(JSON.stringify(st)); }

  function find(st, id) {
    for (var i = 0; i < st.sections.length; i++) if (st.sections[i].id === id) return st.sections[i];
    return null;
  }

  // sectionOf returns the id of the section holding channel ch, or "".
  function sectionOf(st, ch) {
    for (var i = 0; i < st.sections.length; i++) if (st.sections[i].ids.indexOf(ch) >= 0) return st.sections[i].id;
    return "";
  }

  function countIds(st) {
    return st.sections.reduce(function (n, s) { return n + s.ids.length; }, 0);
  }

  // apply returns a new state with op applied. Unknown or invalid
  // operations change nothing, so replaying them is always safe.
  //   { op: "place", ch, to: sectionId | "", index? }  ("" = no section)
  //   { op: "addSection", id, name }
  //   { op: "renameSection", id, name }
  //   { op: "deleteSection", id }
  //   { op: "moveSection", id, index }
  //   { op: "collapse", key: sectionId | "channels" | "dms", on }
  //   { op: "sort", id, sort }
  function apply(state, op) {
    var st = clone(normalize(state));
    if (!op || typeof op !== "object") return st;
    var sec;
    switch (op.op) {
      case "place": {
        if (!validID(op.ch)) return st;
        var to = op.to ? find(st, op.to) : null;
        if (op.to && !to) return st;
        if (to && to.ids.indexOf(op.ch) < 0 && countIds(st) >= MAX_IDS && !sectionOf(st, op.ch)) return st;
        st.sections.forEach(function (s) {
          var i = s.ids.indexOf(op.ch);
          if (i >= 0) s.ids.splice(i, 1);
        });
        if (to) {
          var at = typeof op.index === "number" && op.index >= 0 ? Math.min(op.index, to.ids.length) : to.ids.length;
          to.ids.splice(at, 0, op.ch);
        }
        return st;
      }
      case "addSection": {
        var name = cleanName(op.name);
        if (!name || typeof op.id !== "string" || !ID_RE.test(op.id) || op.id === FAV || find(st, op.id)) return st;
        if (st.sections.length - 1 >= MAX_SECTIONS) return st;
        st.sections.push({ id: op.id, name: name, ids: [], sort: "manual", c: false });
        return st;
      }
      case "renameSection":
        sec = find(st, op.id);
        if (sec && sec.id !== FAV && cleanName(op.name)) sec.name = cleanName(op.name);
        return st;
      case "deleteSection":
        if (op.id !== FAV) st.sections = st.sections.filter(function (s) { return s.id !== op.id; });
        return st;
      case "moveSection": {
        // Absolute position (1 = first after Favourites), so replaying it
        // after a conflict can't move a section twice.
        var i = -1;
        st.sections.forEach(function (s, k) { if (s.id === op.id) i = k; });
        if (i <= 0 || typeof op.index !== "number" || !isFinite(op.index)) return st;
        var j = Math.max(1, Math.min(st.sections.length - 1, Math.floor(op.index)));
        var moved = st.sections.splice(i, 1)[0];
        st.sections.splice(j, 0, moved);
        return st;
      }
      case "collapse":
        if (op.key === "channels" || op.key === "dms") st.c[op.key] = !!op.on;
        else if ((sec = find(st, op.key))) sec.c = !!op.on;
        return st;
      case "sort":
        sec = find(st, op.id);
        if (sec && SORTS.indexOf(op.sort) >= 0) sec.sort = op.sort;
        return st;
    }
    return st;
  }

  function applyAll(state, ops) {
    return (ops || []).reduce(apply, normalize(state));
  }

  // newSectionID makes a section id from random bytes (an array of numbers).
  function newSectionID(bytes) {
    return Array.from(bytes || []).slice(0, 8).map(function (b) { return ((b & 255) % 36).toString(36); }).join("") || "s";
  }

  // layout groups conversations for the sidebar. convs: [{ id, dm (bool),
  // name, last (number, for "recent") }]. Conversations in no section go to
  // Channels or Direct messages, sorted by name; ids of conversations that
  // aren't in convs (left, deleted, not loaded) are skipped.
  function layout(state, convs) {
    var st = normalize(state);
    var byID = new Map();
    convs.forEach(function (c) { byID.set(c.id, c); });
    var placed = new Set();
    var byName = function (a, b) { return String(a.name).localeCompare(String(b.name)); };
    var sections = st.sections.map(function (s) {
      var items = s.ids.map(function (id) { return byID.get(id); }).filter(Boolean);
      items.forEach(function (c) { placed.add(c.id); });
      if (s.sort === "alpha") items.sort(byName);
      else if (s.sort === "recent") items.sort(function (a, b) { return (b.last || 0) - (a.last || 0) || byName(a, b); });
      return { id: s.id, name: s.name, sort: s.sort, c: s.c, items: items };
    });
    var rest = convs.filter(function (c) { return !placed.has(c.id); }).sort(byName);
    return {
      sections: sections,
      channels: rest.filter(function (c) { return !c.dm; }),
      dms: rest.filter(function (c) { return c.dm; }),
      c: st.c,
    };
  }

  return {
    FAV: FAV,
    MAX_SECTIONS: MAX_SECTIONS,
    MAX_IDS: MAX_IDS,
    defaults: defaults,
    normalize: normalize,
    apply: apply,
    applyAll: applyAll,
    sectionOf: sectionOf,
    newSectionID: newSectionID,
    layout: layout,
  };
});
