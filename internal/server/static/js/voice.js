// Voice messages (1.3, Phase 2): the parts that need no DOM, so the same
// file runs in the browser and under `node --test`.
//
// A voice message is an ordinary encrypted audio attachment whose
// attachment entry carries, inside the encrypted message,
//   voice: { d: duration in seconds, w: waveform (base64 of BARS bytes) }
// The server only sees an upload of some size, like any other file.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteVoice = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var MAX_SECONDS = 300;
  var MIN_SECONDS = 0.5;
  var BARS = 64;
  var BITRATE = 32000;
  // Preferred recording formats, best first. Chrome and Firefox record
  // Opus in WebM or Ogg; Safari records AAC in MP4.
  var MIMES = ["audio/webm;codecs=opus", "audio/ogg;codecs=opus", "audio/webm", "audio/mp4"];

  // pickMime returns the first format isSupported(mime) accepts, or "".
  function pickMime(isSupported) {
    for (var i = 0; i < MIMES.length; i++) {
      try { if (isSupported(MIMES[i])) return MIMES[i]; } catch (_) { /* next */ }
    }
    return "";
  }

  // baseMime drops codec parameters: "audio/webm;codecs=opus" -> "audio/webm".
  function baseMime(m) {
    return String(m || "").split(";")[0].trim().toLowerCase();
  }

  function extFor(m) {
    var b = baseMime(m);
    if (b === "audio/mp4") return "m4a";
    if (b === "audio/ogg") return "ogg";
    return "webm";
  }

  function pad(n) { return (n < 10 ? "0" : "") + n; }

  // fileName names a recording made at date d with type m.
  function fileName(d, m) {
    return "voice-message-" + d.getFullYear() + pad(d.getMonth() + 1) + pad(d.getDate()) + "-" +
      pad(d.getHours()) + pad(d.getMinutes()) + pad(d.getSeconds()) + "." + extFor(m);
  }

  // fmtDuration: 42 -> "0:42", 125.4 -> "2:05".
  function fmtDuration(s) {
    s = Math.max(0, Math.floor(Number(s) || 0));
    return Math.floor(s / 60) + ":" + pad(s % 60);
  }

  // bucket reduces a list of loudness levels (0..1, any length) to n bars
  // (0..255), each the loudest level in its slice, scaled so the loudest
  // bar is full height. Silence stays flat.
  function bucket(levels, n) {
    n = n || BARS;
    var out = new Array(n);
    var len = levels ? levels.length : 0;
    var peak = 0;
    for (var i = 0; i < n; i++) {
      var from = Math.floor((i * len) / n);
      var to = Math.max(from + 1, Math.floor(((i + 1) * len) / n));
      var m = 0;
      for (var j = from; j < to && j < len; j++) {
        var v = Number(levels[j]) || 0;
        if (v > m) m = v;
      }
      out[i] = m;
      if (m > peak) peak = m;
    }
    for (var k = 0; k < n; k++) {
      out[k] = peak > 0.01 ? Math.round(Math.min(1, out[k] / peak) * 255) : 0;
    }
    return out;
  }

  function b64(bytes) {
    var s = "";
    for (var i = 0; i < bytes.length; i++) s += String.fromCharCode(bytes[i] & 255);
    return btoa(s);
  }

  function unb64(s) {
    var bin = atob(s);
    var out = new Array(bin.length);
    for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  // meta builds the "voice" field from a duration and loudness levels.
  function meta(seconds, levels) {
    return { d: Math.round(Math.min(MAX_SECONDS, Math.max(0, seconds)) * 10) / 10, w: b64(bucket(levels, BARS)) };
  }

  // parse validates a decrypted "voice" field: { d, bars } or null.
  function parse(v) {
    if (!v || typeof v !== "object" || Array.isArray(v)) return null;
    var d = v.d;
    if (typeof d !== "number" || !isFinite(d) || d <= 0 || d > MAX_SECONDS + 1) return null;
    var bars = null;
    if (typeof v.w === "string" && v.w.length <= 4 * BARS && /^[A-Za-z0-9+/]*={0,2}$/.test(v.w)) {
      try { bars = unb64(v.w); } catch (_) { bars = null; }
    }
    if (!bars || bars.length !== BARS) {
      bars = [];
      for (var i = 0; i < BARS; i++) bars.push(96);
    }
    return { d: d, bars: bars };
  }

  return {
    MAX_SECONDS: MAX_SECONDS,
    MIN_SECONDS: MIN_SECONDS,
    BARS: BARS,
    BITRATE: BITRATE,
    pickMime: pickMime,
    baseMime: baseMime,
    fileName: fileName,
    fmtDuration: fmtDuration,
    bucket: bucket,
    meta: meta,
    parse: parse,
  };
});
