// Scheduled send (1.3, Phase 4): send times, the list of scheduled
// messages and when one must be re-encrypted. Pure JS (no DOM, no network),
// so the same file runs in the browser and under `node --test`.
//
// The browser encrypts a scheduled message when it is scheduled; the server
// posts the envelope at its time. If the conversation key changed meanwhile
// the envelope can't be posted any more: one of the sender's browsers opens
// it and encrypts it again for the current key.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteScheduled = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var HOUR = 3600 * 1000;
  var DAY = 24 * HOUR;
  // Same limits as the server (db.MaxScheduleAhead, CheckSendAt), with a
  // little margin so a time picked at the limit isn't refused in transit.
  var MAX_AHEAD = 365 * DAY;
  var MIN_AHEAD = 60 * 1000;
  var STATUSES = ["pending", "reencrypt", "failed"];

  function at(d, days, hour) {
    var x = new Date(d.getFullYear(), d.getMonth(), d.getDate() + days, hour, 0, 0, 0);
    return x.getTime();
  }

  // presets(now) -> [{ id, label, at }]: in 1 hour, tomorrow at 9:00,
  // Monday at 9:00 (next week's when today is Monday).
  function presets(now) {
    var d = new Date(now);
    var toMonday = ((8 - d.getDay()) % 7) || 7;
    return [
      { id: "1h", label: "In 1 hour", at: now + HOUR },
      { id: "tomorrow", label: "Tomorrow at 9:00", at: at(d, 1, 9) },
      { id: "monday", label: "Monday at 9:00", at: at(d, toMonday, 9) },
    ];
  }

  // check(when, now) -> "" or why the time can't be used.
  function check(when, now) {
    if (typeof when !== "number" || !isFinite(when)) return "Pick a date and time";
    if (when < now + MIN_AHEAD) return "Pick a time in the future";
    if (when > now + MAX_AHEAD) return "Pick a time at most a year from now";
    return "";
  }

  function pad(n) { return (n < 10 ? "0" : "") + n; }

  // toLocalInput(ms) -> "YYYY-MM-DDTHH:MM" for <input type="datetime-local">.
  function toLocalInput(ms) {
    var d = new Date(ms);
    return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) + "T" + pad(d.getHours()) + ":" + pad(d.getMinutes());
  }

  // fromLocalInput("YYYY-MM-DDTHH:MM") -> ms in local time, or NaN.
  function fromLocalInput(s) {
    var m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(String(s || ""));
    if (!m) return NaN;
    var d = new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], 0, 0);
    // Reject dates the Date constructor rolled over (Feb 31 -> Mar 3).
    if (d.getMonth() !== +m[2] - 1 || d.getDate() !== +m[3]) return NaN;
    return d.getTime();
  }

  // dayWord(when, now) -> "Today", "Tomorrow" or "" (some other day).
  function dayWord(when, now) {
    var a = new Date(now), b = new Date(when);
    var start = new Date(a.getFullYear(), a.getMonth(), a.getDate()).getTime();
    var diff = Math.round((new Date(b.getFullYear(), b.getMonth(), b.getDate()).getTime() - start) / DAY);
    return diff === 0 ? "Today" : diff === 1 ? "Tomorrow" : "";
  }

  // normalize(raw) -> a scheduled message from the server, or null if it
  // isn't one.
  function normalize(raw) {
    if (!raw || typeof raw !== "object") return null;
    var id = raw.id, ch = raw.channel, at = raw.sendAt;
    if (!Number.isInteger(id) || id <= 0 || !Number.isInteger(ch) || ch <= 0 || typeof at !== "number") return null;
    if (typeof raw.content !== "string" || !raw.content) return null;
    return {
      id: id,
      channel: ch,
      parent: Number.isInteger(raw.parent) && raw.parent > 0 ? raw.parent : 0,
      content: raw.content,
      sendAt: at,
      status: STATUSES.indexOf(raw.status) >= 0 ? raw.status : "pending",
      error: typeof raw.error === "string" ? raw.error.slice(0, 200) : "",
    };
  }

  // sorted(items) -> soonest first, failed ones last.
  function sorted(items) {
    return items.slice().sort(function (a, b) {
      var fa = a.status === "failed" ? 1 : 0, fb = b.status === "failed" ? 1 : 0;
      return fa - fb || a.sendAt - b.sendAt || a.id - b.id;
    });
  }

  // countFor(items, channel, parent) -> waiting messages for one composer
  // (parent 0: the conversation itself, not its threads).
  function countFor(items, channel, parent) {
    return items.filter(function (s) {
      return s.channel === channel && s.parent === (parent || 0) && s.status !== "failed";
    }).length;
  }

  // needsReencrypt(item, envEpoch, ch) -> whether this browser should
  // encrypt the item again: the server said so, or it is still waiting but
  // was encrypted for an older key than the conversation has now (done
  // ahead of time so it isn't sent late). ch: { epoch, rotate }.
  function needsReencrypt(item, envEpoch, ch) {
    if (!item || !ch || item.status === "failed") return false;
    if (item.status === "reencrypt") return true;
    return ch.epoch > 0 && !ch.rotate && envEpoch > 0 && envEpoch < ch.epoch;
  }

  // attachmentRisk(retentionSeconds, when, now): an attachment uploaded now
  // to a conversation with disappearing messages is deleted after the
  // retention period; the message must be sent before that.
  function attachmentRisk(retentionSeconds, when, now) {
    return retentionSeconds > 0 && when - now > retentionSeconds * 1000 - HOUR;
  }

  return {
    MAX_AHEAD: MAX_AHEAD,
    presets: presets,
    check: check,
    toLocalInput: toLocalInput,
    fromLocalInput: fromLocalInput,
    dayWord: dayWord,
    normalize: normalize,
    sorted: sorted,
    countFor: countFor,
    needsReencrypt: needsReencrypt,
    attachmentRisk: attachmentRisk,
  };
});
