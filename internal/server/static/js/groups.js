// User groups (1.3, Phase 5): @handle mentions that reach a team. Pure JS
// (no DOM, no network), so the same file runs in the browser and under
// `node --test`.
//
// Groups and their members are public on the server, like the people list.
// A group mention is resolved by each reader's browser, like any mention:
// only the group's members who are in the conversation see the message at
// all, so nobody outside it is added or notified.
//
// Group: { id, handle, name, description, createdBy, members: [username…] }
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteGroups = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var MENTION_RE = /(^|[^\w@])@([A-Za-z0-9_-]{1,32})\b/g;
  var HANDLE_RE = /^[A-Za-z0-9_-]{1,32}$/;
  var RESERVED = ["channel", "all", "here", "everyone"];

  // normalize(raw) -> a group from the server, or null.
  function normalize(raw) {
    if (!raw || typeof raw !== "object") return null;
    if (!Number.isInteger(raw.id) || raw.id <= 0 || typeof raw.handle !== "string" || !HANDLE_RE.test(raw.handle)) return null;
    var members = Array.isArray(raw.members) ? raw.members.filter(function (m) { return typeof m === "string" && HANDLE_RE.test(m); }) : [];
    return {
      id: raw.id,
      handle: raw.handle,
      name: typeof raw.name === "string" ? raw.name.slice(0, 64) : raw.handle,
      description: typeof raw.description === "string" ? raw.description.slice(0, 250) : "",
      createdBy: typeof raw.createdBy === "string" ? raw.createdBy : "",
      members: members,
    };
  }

  // checkHandle(handle, taken(name) -> bool) -> "" or what is wrong.
  function checkHandle(handle, taken) {
    if (!HANDLE_RE.test(handle || "")) return "A handle is 1-32 letters, digits, '_' or '-'";
    if (RESERVED.indexOf(handle.toLowerCase()) >= 0) return "@" + handle + " is reserved";
    if (taken && taken(handle)) return "@" + handle + " is taken by a person or another group";
    return "";
  }

  // index(groups) -> lowercase handle -> group.
  function index(groups) {
    var out = Object.create(null);
    groups.forEach(function (g) { out[g.handle.toLowerCase()] = g; });
    return out;
  }

  // mentioned(text, byHandle) -> the groups text mentions (each once).
  function mentioned(text, byHandle) {
    var out = [], seen = Object.create(null);
    if (!text) return out;
    var re = new RegExp(MENTION_RE.source, "g");
    var m;
    while ((m = re.exec(text))) {
      var k = m[2].toLowerCase();
      var g = byHandle[k];
      if (g && !seen[k]) {
        seen[k] = true;
        out.push(g);
      }
    }
    return out;
  }

  // mine(groups, me) -> handles of the groups me is in.
  function mine(groups, me) {
    var lower = String(me || "").toLowerCase();
    return groups.filter(function (g) {
      return g.members.some(function (n) { return n.toLowerCase() === lower; });
    }).map(function (g) { return g.handle; });
  }

  // reach(groups, inConversation(name) -> bool, me) -> how many people a
  // mention of these groups notifies: their members in the conversation,
  // each once, not counting me.
  function reach(groups, inConversation, me) {
    var seen = Object.create(null), n = 0;
    groups.forEach(function (g) {
      g.members.forEach(function (name) {
        var k = name.toLowerCase();
        if (seen[k] || name === me || !inConversation(name)) return;
        seen[k] = true;
        n++;
      });
    });
    return n;
  }

  // suggest(groups, q) -> groups whose handle or name matches q, handle
  // prefix matches first.
  function suggest(groups, q) {
    q = String(q || "").toLowerCase();
    return groups.filter(function (g) {
      return g.handle.toLowerCase().indexOf(q) >= 0 || g.name.toLowerCase().indexOf(q) >= 0;
    }).sort(function (a, b) {
      var pa = a.handle.toLowerCase().indexOf(q) === 0 ? 0 : 1, pb = b.handle.toLowerCase().indexOf(q) === 0 ? 0 : 1;
      return pa - pb || a.handle.localeCompare(b.handle);
    });
  }

  // memberDiff(before, after) -> { add, remove } usernames.
  function memberDiff(before, after) {
    return {
      add: after.filter(function (n) { return before.indexOf(n) < 0; }),
      remove: before.filter(function (n) { return after.indexOf(n) < 0; }),
    };
  }

  return {
    normalize: normalize,
    checkHandle: checkHandle,
    index: index,
    mentioned: mentioned,
    mine: mine,
    reach: reach,
    suggest: suggest,
    memberDiff: memberDiff,
  };
});
