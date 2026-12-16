// Encrypted poll helpers (Phase 2.1): slash-command parsing, validation,
// summary text, and vote tallying. Pure JS (no DOM, no network) so it runs
// identically in the browser and under `node --test`.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HyttePolls = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var MAX_QUESTION = 200;
  var MAX_OPTION = 100;
  var MIN_OPTIONS = 2;
  var MAX_OPTIONS = 10;

  // parsePollCommand parses:
  //   "/poll" -> { question: "", options: [] }
  //   "/poll Where to eat?" -> { question: "Where to eat?", options: [] }
  //   '/poll "Lunch?" "Ramen" "Tacos"' -> { question: "Lunch?", options: ["Ramen", "Tacos"] }
  // Returns null if text is not a /poll command.
  function parsePollCommand(text) {
    var m = /^\/poll(?:\s+([\s\S]*))?$/i.exec(String(text || "").trim());
    if (!m) return null;
    var rest = (m[1] || "").trim();
    if (!rest) return { question: "", options: [] };
    if (rest.charAt(0) === '"') {
      var parts = [];
      var re = /"((?:\\.|[^"\\])*)"/g;
      var hit;
      while ((hit = re.exec(rest))) {
        parts.push(hit[1].replace(/\\"/g, '"').trim());
      }
      if (parts.length) {
        return { question: parts[0] || "", options: parts.slice(1).filter(Boolean).slice(0, MAX_OPTIONS) };
      }
    }
    return { question: rest.slice(0, MAX_QUESTION), options: [] };
  }

  // validatePoll validates and normalizes a poll definition for encryption.
  // Returns { ok: true, poll } or { ok: false, error }.
  function validatePoll(raw) {
    if (!raw || typeof raw !== "object") return { ok: false, error: "Invalid poll" };
    var q = String(raw.question || "").trim();
    if (!q) return { ok: false, error: "Enter a poll question" };
    if (q.length > MAX_QUESTION) return { ok: false, error: "Question must be at most " + MAX_QUESTION + " characters" };
    var seen = {};
    var opts = [];
    (raw.options || []).forEach(function (o) {
      var label = String(typeof o === "string" ? o : (o && o.label) || "").trim();
      if (!label) return;
      var k = label.toLowerCase();
      if (seen[k]) return;
      seen[k] = true;
      opts.push({ id: "o" + (opts.length + 1), label: label.slice(0, MAX_OPTION) });
    });
    if (opts.length < MIN_OPTIONS) return { ok: false, error: "Add at least " + MIN_OPTIONS + " distinct options" };
    if (opts.length > MAX_OPTIONS) opts = opts.slice(0, MAX_OPTIONS);
    var closesAt = Number(raw.closesAt) || 0;
    if (closesAt < 0) closesAt = 0;
    return {
      ok: true,
      poll: {
        question: q,
        options: opts,
        multi: !!raw.multi,
        anonymous: !!raw.anonymous,
        closesAt: closesAt,
      },
    };
  }

  // summarizePoll builds a readable fallback summary stored in payload.t
  // for local search indexing and notifications.
  function summarizePoll(poll) {
    return "📊 Poll: " + String((poll && poll.question) || "").trim();
  }

  // computeTallies joins decrypted poll options with server poll state and
  // computed HMAC tags.
  function computeTallies(pollDef, state, tags, me) {
    var votes = (state && state.votes) || {};
    var mySet = {};
    ((state && state.myTags) || []).forEach(function (t) { mySet[t] = true; });
    var totalVotes = 0;
    var rows = (pollDef.options || []).map(function (opt, i) {
      var tag = tags[i] || "";
      var v = (tag && votes[tag]) || null;
      var count = v ? (v.count || 0) : 0;
      var users = v && Array.isArray(v.users) ? v.users : [];
      var voted = !!(tag && (mySet[tag] || (me && users.indexOf(me) >= 0)));
      totalVotes += count;
      return { id: opt.id, label: opt.label, tag: tag, count: count, users: users, voted: voted, pct: 0 };
    });
    var denom = (state && state.totalVoters) || totalVotes || 0;
    if (denom > 0) {
      rows.forEach(function (r) { r.pct = Math.round((r.count / denom) * 100); });
    }
    return { rows: rows, totalVoters: (state && state.totalVoters) || 0, totalVotes: totalVotes };
  }

  return {
    MAX_QUESTION: MAX_QUESTION,
    MAX_OPTION: MAX_OPTION,
    MIN_OPTIONS: MIN_OPTIONS,
    MAX_OPTIONS: MAX_OPTIONS,
    parsePollCommand: parsePollCommand,
    validatePoll: validatePoll,
    summarizePoll: summarizePoll,
    computeTallies: computeTallies,
  };
});
