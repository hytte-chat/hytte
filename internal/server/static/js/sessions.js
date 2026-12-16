// Session User-Agent parser & retention formatting helpers (Phase 3.1 + 3.3).
// Pure JS (no DOM, no network) so it runs identically in browser and Node tests.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteSessions = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  function parseUA(ua) {
    var s = String(ua || "").trim();
    if (!s) return "Unknown device";
    var browser = "Browser";
    if (/Edg\//.test(s)) browser = "Edge";
    else if (/OPR\/|Opera/.test(s)) browser = "Opera";
    else if (/Firefox\//.test(s) || /FxiOS\//.test(s)) browser = "Firefox";
    else if (/CriOS\//.test(s) || (/Chrome\//.test(s) && !/Chromium\//.test(s))) browser = "Chrome";
    else if (/Chromium\//.test(s)) browser = "Chromium";
    else if (/Safari\//.test(s) && !/Chrome\//.test(s)) browser = "Safari";
    else if (/curl\//i.test(s)) browser = "curl";

    var os = "";
    if (/iPhone|iPad|iPod/.test(s)) os = /iPad/.test(s) ? "iPadOS" : "iOS";
    else if (/Android/.test(s)) os = "Android";
    else if (/Macintosh|Mac OS X/.test(s)) os = "macOS";
    else if (/Windows/.test(s)) os = "Windows";
    else if (/CrOS/.test(s)) os = "ChromeOS";
    else if (/Linux/.test(s)) os = "Linux";

    return os ? browser + " on " + os : browser;
  }

  function fmtRetention(sec) {
    sec = Number(sec) || 0;
    if (sec <= 0) return "";
    if (sec % 86400 === 0) {
      var d = sec / 86400;
      return d === 1 ? "24h" : d + "d";
    }
    if (sec % 3600 === 0) return (sec / 3600) + "h";
    return Math.round(sec / 60) + "m";
  }

  return {
    parseUA: parseUA,
    fmtRetention: fmtRetention,
  };
});
